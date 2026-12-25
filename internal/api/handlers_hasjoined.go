package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"felis.lolicon.best/internal/netguard"
)

// Third-party profiles use source-namespaced UUIDs; chat signatures over their native UUIDs require unsigned-chat support.

// felisAuthNS must remain stable to preserve third-party player identities.
var felisAuthNS = uuid.NewSHA1(uuid.NameSpaceURL, []byte("nano.felis.lolicon.best/auth-source"))

// authHTTPClient bounds each source request; sources are queried sequentially in priority order.
var authHTTPClient = &http.Client{
	Timeout:   5 * time.Second,
	Transport: upstreamTransport,
	// Reject redirects to prevent configured sources from targeting arbitrary URLs or recursively calling this listener.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// upstreamTransport separately bounds headers and rejects link-local addresses; the body limit does not cover headers.
var upstreamTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxResponseHeaderBytes = 16 << 10
	t.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: netguard.RefuseLinkLocal}).DialContext
	return t
}()

// AuthSource order sets priority; Identity trusts native UUIDs, while other sources are rewritten into felisAuthNS.
type AuthSource struct {
	Tag      string
	Prefix   string
	URL      string
	APIURL   string
	Identity bool
}

// sessionProfile preserves signed properties verbatim and emits an array because Velocity rejects missing or null properties.
type sessionProfile struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Properties []json.RawMessage `json:"properties"`
}

func (a *API) normalizeHasJoinedProfile(ctx context.Context, sources []AuthSource, src AuthSource, prof *sessionProfile) (uuid.UUID, bool) {
	// Keep Mojang UUIDs unchanged and namespace third-party UUIDs before returning them downstream.
	canonical, err := canonicalProfileUUID(src, prof.ID)
	if err != nil {
		return uuid.UUID{}, false
	}
	if !src.Identity {
		// Treat third-party profile names as untrusted even after upstream resolution.
		if !mcUsernameRe.MatchString(prof.Name) {
			return uuid.UUID{}, false
		}
		prof.Name = a.thirdPartyName(ctx, sources, src, canonical.String(), prof.Name)
	}
	return canonical, true
}

// thirdPartyName keeps the in-game name last given to mcUUID under the same sources while a lookup that decides it fails.
func (a *API) thirdPartyName(ctx context.Context, sources []AuthSource, src AuthSource, mcUUID, name string) string {
	if src.Identity {
		return name
	}
	sourcesRevision := revisionOf(sources)
	decided, known := decideProfileName(ctx, sources, src, name)
	if known {
		if err := a.Repo.SaveThirdPartyName(ctx, mcUUID, name, decided, sourcesRevision); err != nil {
			log.Printf("api: remember the in-game name of %s: %v", mcUUID, err)
		}
		return decided
	}
	stored, err := a.Repo.ThirdPartyName(ctx, mcUUID, name, sourcesRevision)
	if err == nil {
		return stored
	}
	if !errors.Is(err, ErrNotFound) {
		log.Printf("api: read the in-game name of %s: %v", mcUUID, err)
	}
	return decided
}

// decideProfileName renames a third-party player whose name belongs to an official account or to a third-party source listed earlier; known is false when a failed lookup decided.
func decideProfileName(ctx context.Context, sources []AuthSource, src AuthSource, name string) (decided string, known bool) {
	prefixed := prefixedName(src.Prefix, name)
	lookupFailed := false
	if hasIdentitySource(sources) {
		taken, answered := isPremiumName(ctx, name)
		if taken && answered {
			return prefixed, true
		}
		lookupFailed = !answered
	}
	for _, earlier := range sources {
		if earlier.Tag == src.Tag {
			break
		}
		if earlier.Identity {
			continue
		}
		taken, answered := sourceHoldsName(ctx, earlier, name)
		if taken && answered {
			return prefixed, true
		}
		lookupFailed = lookupFailed || !answered
	}
	if lookupFailed {
		return prefixed, false
	}
	return name, true
}

// sourceHoldsName treats a source that cannot be asked as holding the name; known is false when the lookup failed.
func sourceHoldsName(ctx context.Context, src AuthSource, name string) (taken, known bool) {
	_, err := lookupSourceProfile(ctx, src, name)
	if err == nil {
		return true, true
	}
	var refused *apiError
	if !errors.As(err, &refused) {
		return true, false
	}
	switch refused.code {
	case "minecraft_profile_not_found":
		return false, true
	case "auth_source_lookup_unsupported":
		return true, true
	}
	return true, false
}

// handleHasJoined accepts the tokenless sessionserver protocol; rejected sessions return 204.
func (a *API) handleHasJoined(w http.ResponseWriter, r *http.Request) {
	// Close requests with unexpected bodies so net/http cannot block draining a body that never arrives.
	if r.ContentLength != 0 {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	username, serverID, ip := q.Get("username"), q.Get("serverId"), q.Get("ip")
	if username == "" || serverID == "" ||
		len(username) > maxHasJoinedParam || len(serverID) > maxHasJoinedParam || len(ip) > maxHasJoinedParam {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	sources, err := a.currentAuthSources(r.Context())
	if err != nil {
		log.Printf("hasJoined: read authentication sources: %v", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	prof, src, failed := resolveHasJoinedFromSources(r.Context(), sources, username, serverID, ip)
	if prof == nil {
		if failed {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	canonical, ok := a.normalizeHasJoinedProfile(r.Context(), sources, src, prof)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Apply the global blacklist to the canonical dashed UUID on every login, including clients without the limbo plugin.
	barred, err := a.Repo.IsUsernameBlacklisted(r.Context(), canonical.String())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if barred {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	a.recordRecentHasJoined(canonical.String())
	prof.ID = hex.EncodeToString(canonical[:])
	if prof.Properties == nil {
		prof.Properties = []json.RawMessage{} // encode an array instead of null
	}
	writeJSON(w, http.StatusOK, prof)
}

const (
	recentHasJoinedTTL = 65 * time.Minute // outlasts the longest login wait, during which bind codes are renewed
	recentHasJoinedMax = 4096
)

func (a *API) recordRecentHasJoined(mcUUID string) {
	now := a.now()
	a.recentJoinsMu.Lock()
	defer a.recentJoinsMu.Unlock()
	if a.recentJoins == nil {
		a.recentJoins = make(map[string]time.Time)
	}
	if len(a.recentJoins) >= recentHasJoinedMax {
		for k, at := range a.recentJoins {
			if now.Sub(at) > recentHasJoinedTTL {
				delete(a.recentJoins, k)
			}
		}
		if len(a.recentJoins) >= recentHasJoinedMax {
			clear(a.recentJoins)
		}
	}
	a.recentJoins[mcUUID] = now
}

func (a *API) hasRecentJoined(mcUUID string) bool {
	now := a.now()
	a.recentJoinsMu.Lock()
	defer a.recentJoinsMu.Unlock()
	at, ok := a.recentJoins[mcUUID]
	if !ok {
		return false
	}
	if now.Sub(at) > recentHasJoinedTTL {
		delete(a.recentJoins, mcUUID)
		return false
	}
	return true
}

const maxHasJoinedParam = 64

var mcUsernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`)

const mcUsernameMax = 16

// prefixedName truncates to the protocol limit; collisions may reject a connection but do not merge UUID identities.
func prefixedName(prefix, name string) string {
	p := prefix + "_"
	if keep := mcUsernameMax - len(p); len(name) > keep {
		name = name[:keep]
	}
	return p + name
}

// canonicalProfileUUID preserves the source-native ID byte-for-byte to maintain existing third-party identities.
func canonicalProfileUUID(src AuthSource, nativeID string) (uuid.UUID, error) {
	if src.Identity {
		return uuid.Parse(nativeID)
	}
	return uuid.NewMD5(felisAuthNS, []byte(src.Tag+":"+nativeID)), nil
}

const mojangProfileAPI = "https://api.mojang.com/users/profiles/minecraft/"

// profileHTTPClient uses a shorter timeout for the second Mojang lookup; failures conservatively reserve the name.
var profileHTTPClient = &http.Client{Timeout: 2 * time.Second, Transport: upstreamTransport}

// Cache free names briefly because purchase can invalidate them; stale reserved names cost only a prefix.
const (
	premiumTakenTTL = 24 * time.Hour
	premiumFreeTTL  = 10 * time.Minute
	premiumCacheMax = 4096
)

type premiumEntry struct {
	taken bool
	at    time.Time
}

var premiumNames = struct {
	sync.Mutex
	m map[string]premiumEntry
}{m: make(map[string]premiumEntry)}

// isPremiumName treats lookup failures as taken but not known, including after an expired free-name cache entry.
func isPremiumName(ctx context.Context, username string) (taken, known bool) {
	key := strings.ToLower(username)

	premiumNames.Lock()
	cached, hit := premiumNames.m[key]
	premiumNames.Unlock()
	if hit && time.Since(cached.at) < premiumTTL(cached.taken) {
		return cached.taken, true
	}

	taken, err := lookupPremiumName(ctx, username)
	if err != nil {
		return true, false
	}

	premiumNames.Lock()
	// Bound cache memory by clearing it; additional lookups still fail closed when Mojang is unavailable.
	if len(premiumNames.m) >= premiumCacheMax {
		clear(premiumNames.m)
	}
	premiumNames.m[key] = premiumEntry{taken: taken, at: time.Now()}
	premiumNames.Unlock()
	return taken, true
}

func premiumTTL(taken bool) time.Duration {
	if taken {
		return premiumTakenTTL
	}
	return premiumFreeTTL
}

func drainAndClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 4096))
	body.Close()
}

// lookupPremiumName treats only 404 or legacy 204 as free; outages and throttling are errors.
func lookupPremiumName(ctx context.Context, username string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mojangProfileAPI+url.PathEscape(username), nil)
	if err != nil {
		return false, err
	}
	resp, err := profileHTTPClient.Do(req)
	if err != nil {
		return false, err
	}
	defer drainAndClose(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound, http.StatusNoContent:
		return false, nil
	default:
		return false, fmt.Errorf("mojang profile api: %s", resp.Status)
	}
}

func queryHasJoinedSource(ctx context.Context, src AuthSource, username, serverID, ip string) (prof *sessionProfile, failed bool) {
	u := src.URL + "?username=" + url.QueryEscape(username) + "&serverId=" + url.QueryEscape(serverID)
	if ip != "" {
		u += "&ip=" + url.QueryEscape(ip)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		log.Printf("hasJoined: source %q: %v", src.Tag, err)
		return nil, true
	}
	resp, err := authHTTPClient.Do(req)
	if err != nil {
		log.Printf("hasJoined: source %q: %v", src.Tag, err)
		return nil, true
	}
	defer drainAndClose(resp.Body)

	if resp.StatusCode == http.StatusNoContent {
		return nil, false
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		log.Printf("hasJoined: source %q answered %s with Location %q; redirects are not followed, so set its url to the final endpoint", src.Tag, resp.Status, resp.Header.Get("Location"))
		return nil, true
	}
	if resp.StatusCode != http.StatusOK {
		log.Printf("hasJoined: source %q answered %s", src.Tag, resp.Status)
		return nil, true
	}

	var p sessionProfile
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&p); err != nil || p.ID == "" {
		log.Printf("hasJoined: source %q answered 200 without a usable profile (err=%v)", src.Tag, err)
		return nil, true
	}
	// Validate a profile before accepting its source so an unusable response cannot hide later valid sources.
	if src.Identity {
		if _, err := uuid.Parse(p.ID); err != nil {
			log.Printf("hasJoined: identity source %q answered 200 with an unparseable profile id %q", src.Tag, p.ID)
			return nil, true
		}
	} else if !mcUsernameRe.MatchString(p.Name) {
		log.Printf("hasJoined: source %q answered 200 with an unusable profile name %q", src.Tag, p.Name)
		return nil, true
	}
	return &p, false
}

func resolveHasJoinedFromSources(ctx context.Context, sources []AuthSource, username, serverID, ip string) (prof *sessionProfile, src AuthSource, failed bool) {
	for _, src := range sources {
		p, srcFailed := queryHasJoinedSource(ctx, src, username, serverID, ip)
		if srcFailed {
			failed = true
			continue
		}
		if p != nil {
			return p, src, failed
		}
	}
	return nil, AuthSource{}, failed
}
