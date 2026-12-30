package api

import (
	"cmp"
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
	"slices"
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

// normalizeHasJoinedProfile reports false for an unusable profile and fails when the player can get no in-game name.
func (a *API) normalizeHasJoinedProfile(ctx context.Context, sources []AuthSource, src AuthSource, prof *sessionProfile, silent []string) (uuid.UUID, bool, error) {
	// Keep Mojang UUIDs unchanged and namespace third-party UUIDs before returning them downstream.
	canonical, err := canonicalProfileUUID(src, prof.ID)
	if err != nil {
		return uuid.UUID{}, false, nil
	}
	if src.Identity {
		return canonical, true, nil
	}
	// Treat third-party profile names as untrusted even after upstream resolution.
	if !mcUsernameRe.MatchString(prof.Name) {
		return uuid.UUID{}, false, nil
	}
	prof.Name, err = a.thirdPartyName(ctx, sources, src, canonical.String(), prof.Name, silent...)
	return canonical, err == nil, err
}

var errGameNameTaken = newError(http.StatusConflict, "in_game_name_taken",
	"every in-game name this player could be given belongs to another player")

// thirdPartyName gives mcUUID an in-game name no other player holds, and keeps the last one while a lookup that decides it fails; the sources in silent are not asked again.
func (a *API) thirdPartyName(ctx context.Context, sources []AuthSource, src AuthSource, mcUUID, name string, silent ...string) (string, error) {
	if src.Identity {
		return name, nil
	}
	reservedByPrefix, err := a.prefixReserves(ctx, sources, mcUUID, name)
	if err != nil {
		return "", err
	}
	taken, known := true, true
	if !reservedByPrefix {
		taken, known = nameTaken(ctx, sources, src, name, silent)
	}
	sourcesRevision := revisionOf(sources)
	if !taken {
		return a.claimThirdPartyName(ctx, src, mcUUID, name, name, sourcesRevision)
	}
	if !known {
		if stored := a.storedThirdPartyName(ctx, mcUUID, name, sourcesRevision); stored != "" {
			return stored, nil
		}
	}
	reserved, known := reservedName(ctx, sources, src, mcUUID, name)
	if !known {
		if stored := a.storedThirdPartyName(ctx, mcUUID, name, sourcesRevision); stored != "" {
			return stored, nil
		}
	}
	return a.claimThirdPartyName(ctx, src, mcUUID, name, reserved, sourcesRevision)
}

// storedThirdPartyName is empty when no name was given to mcUUID under the same profile name and sources.
func (a *API) storedThirdPartyName(ctx context.Context, mcUUID, name, sourcesRevision string) string {
	stored, err := a.Repo.ThirdPartyName(ctx, mcUUID, name, sourcesRevision)
	if err != nil && !errors.Is(err, ErrNotFound) {
		log.Printf("api: read an in-game name: %v", err)
	}
	return stored
}

// claimThirdPartyName records gameName for mcUUID, or a distinct name when another player holds gameName.
func (a *API) claimThirdPartyName(ctx context.Context, src AuthSource, mcUUID, name, gameName, sourcesRevision string) (string, error) {
	distinct := distinctName(src.Prefix, name, mcUUID)
	for _, candidate := range []string{gameName, distinct} {
		err := a.Repo.SaveThirdPartyName(ctx, mcUUID, name, candidate, sourcesRevision)
		if err == nil {
			return candidate, nil
		}
		if !errors.Is(err, ErrConflict) {
			log.Printf("api: remember an in-game name: %v", err)
			return cmp.Or(a.storedThirdPartyName(ctx, mcUUID, name, sourcesRevision), distinct), nil
		}
	}
	return "", errGameNameTaken
}

// prefixReserves reports a name that looks prefixed and was never given to mcUUID.
func (a *API) prefixReserves(ctx context.Context, sources []AuthSource, mcUUID, name string) (bool, error) {
	if len(sources) < 2 || !hasSourcePrefix(sources, name) {
		return false, nil
	}
	held, err := a.Repo.HoldsThirdPartyName(ctx, mcUUID, name)
	return !held, err
}

// nameTaken reports a name that belongs to an official account or to a third-party source listed earlier; known is false when a failed lookup decided.
func nameTaken(ctx context.Context, sources []AuthSource, src AuthSource, name string, silent []string) (taken, known bool) {
	known = true
	if hasIdentitySource(sources) {
		premium, answered := isPremiumName(ctx, name)
		if premium && answered {
			return true, true
		}
		known = answered
	}
	for _, earlier := range sources {
		if earlier.Tag == src.Tag {
			break
		}
		if earlier.Identity {
			continue
		}
		if slices.Contains(silent, earlier.Tag) {
			known = false
			continue
		}
		held, answered := sourceHoldsName(ctx, earlier, name)
		if held && answered {
			return true, true
		}
		known = known && answered
	}
	return !known, known
}

// hasSourcePrefix ignores case.
func hasSourcePrefix(sources []AuthSource, name string) bool {
	return slices.ContainsFunc(sources, func(s AuthSource) bool {
		return !s.Identity && strings.HasPrefix(strings.ToLower(name), strings.ToLower(s.Prefix)+"_")
	})
}

// reservedName is the prefixed name, or a distinct one when an official account holds the prefixed name; known is false when that lookup failed.
func reservedName(ctx context.Context, sources []AuthSource, src AuthSource, mcUUID, name string) (reserved string, known bool) {
	prefixed := prefixedName(src.Prefix, name)
	if !hasIdentitySource(sources) {
		return prefixed, true
	}
	premium, answered := isPremiumName(ctx, prefixed)
	if premium && answered {
		return distinctName(src.Prefix, name, mcUUID), true
	}
	return prefixed, answered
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
	prof, src, failed, silent := resolveHasJoinedFromSources(r.Context(), sources, username, serverID, ip)
	if prof == nil {
		if failed {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	canonical, ok, err := a.normalizeHasJoinedProfile(r.Context(), sources, src, prof, silent)
	if err != nil {
		log.Printf("hasJoined: %s from source %q: %v", canonical, src.Tag, err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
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

	a.recordRecentHasJoined(canonical.String(), prof.Name)
	a.savePlayerName(r.Context(), canonical.String())
	a.savePlayerProfile(r.Context(), canonical.String(), prof)
	prof.ID = hex.EncodeToString(canonical[:])
	if prof.Properties == nil {
		prof.Properties = []json.RawMessage{} // encode an array instead of null
	}
	writeJSON(w, http.StatusOK, prof)
}

const (
	recentHasJoinedTTL = 65 * time.Minute // outlasts the longest login wait, during which bind codes are renewed
	recentHasJoinedMax = 4096
	savePlayerNameWait = time.Second
)

type recentJoin struct {
	at         time.Time
	playerName string
}

func (a *API) recordRecentHasJoined(mcUUID, playerName string) {
	now := a.now()
	a.recentJoinsMu.Lock()
	defer a.recentJoinsMu.Unlock()
	if a.recentJoins == nil {
		a.recentJoins = make(map[string]recentJoin)
	}
	if len(a.recentJoins) >= recentHasJoinedMax {
		for k, join := range a.recentJoins {
			if now.Sub(join.at) > recentHasJoinedTTL {
				delete(a.recentJoins, k)
			}
		}
		if len(a.recentJoins) >= recentHasJoinedMax {
			clear(a.recentJoins)
		}
	}
	a.recentJoins[mcUUID] = recentJoin{at: now, playerName: playerName}
}

func (a *API) lastRecentJoin(mcUUID string) (recentJoin, bool) {
	now := a.now()
	a.recentJoinsMu.Lock()
	defer a.recentJoinsMu.Unlock()
	join, ok := a.recentJoins[mcUUID]
	if !ok {
		return recentJoin{}, false
	}
	if now.Sub(join.at) > recentHasJoinedTTL {
		delete(a.recentJoins, mcUUID)
		return recentJoin{}, false
	}
	return join, true
}

func (a *API) hasRecentJoined(mcUUID string) bool {
	_, ok := a.lastRecentJoin(mcUUID)
	return ok
}

// savePlayerName stores the in-game name of the player's recent login and only logs a failure, so that login and linking go on.
func (a *API) savePlayerName(ctx context.Context, mcUUID string) {
	join, ok := a.lastRecentJoin(mcUUID)
	if !ok || join.playerName == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, savePlayerNameWait)
	defer cancel()
	if err := a.Repo.SavePlayerName(ctx, mcUUID, join.playerName); err != nil {
		log.Printf("api: save the in-game name of %s: %v", mcUUID, err)
	}
}

// savePlayerProfile only logs a failure, so that the login goes on.
func (a *API) savePlayerProfile(ctx context.Context, mcUUID string, prof *sessionProfile) {
	ctx, cancel := context.WithTimeout(ctx, savePlayerNameWait)
	defer cancel()
	if err := a.Repo.SavePlayerProfile(ctx, mcUUID, prof.Name, skinURLOf(prof.Properties)); err != nil {
		log.Printf("api: save the skin of %s: %v", mcUUID, err)
	}
}

const maxHasJoinedParam = 64

var mcUsernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`)

const mcUsernameMax = 16

// prefixedName truncates to the protocol limit, so two names can give the same result.
func prefixedName(prefix, name string) string {
	return prefixedNameWithTail(prefix, name, "")
}

// distinctName ends in the first digits of the player's own UUID.
func distinctName(prefix, name, mcUUID string) string {
	return prefixedNameWithTail(prefix, name, "_"+mcUUID[:6])
}

func prefixedNameWithTail(prefix, name, tail string) string {
	p := prefix + "_"
	if keep := mcUsernameMax - len(p) - len(tail); len(name) > keep {
		name = name[:keep]
	}
	return p + name + tail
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

// withoutURL drops the request address, which holds the player's name and IP.
func withoutURL(err error) error {
	var failed *url.Error
	if errors.As(err, &failed) {
		return failed.Err
	}
	return err
}

// queryHasJoinedSource reports silent only for a failed source that gave no answer at all.
func queryHasJoinedSource(ctx context.Context, src AuthSource, username, serverID, ip string) (prof *sessionProfile, failed, silent bool) {
	u := src.URL + "?username=" + url.QueryEscape(username) + "&serverId=" + url.QueryEscape(serverID)
	if ip != "" {
		u += "&ip=" + url.QueryEscape(ip)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		log.Printf("hasJoined: source %q: %v", src.Tag, withoutURL(err))
		return nil, true, false
	}
	resp, err := authHTTPClient.Do(req)
	if err != nil {
		log.Printf("hasJoined: source %q: %v", src.Tag, withoutURL(err))
		return nil, true, true
	}
	defer drainAndClose(resp.Body)

	if resp.StatusCode == http.StatusNoContent {
		return nil, false, false
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		target, _, _ := strings.Cut(resp.Header.Get("Location"), "?")
		log.Printf("hasJoined: source %q answered %s with Location %q; redirects are not followed, so set its url to the final endpoint", src.Tag, resp.Status, target)
		return nil, true, false
	}
	if resp.StatusCode != http.StatusOK {
		log.Printf("hasJoined: source %q answered %s", src.Tag, resp.Status)
		return nil, true, false
	}

	var p sessionProfile
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&p); err != nil || p.ID == "" {
		log.Printf("hasJoined: source %q answered 200 without a usable profile (err=%v)", src.Tag, err)
		return nil, true, false
	}
	// Validate a profile before accepting its source so an unusable response cannot hide later valid sources.
	if src.Identity {
		if _, err := uuid.Parse(p.ID); err != nil {
			log.Printf("hasJoined: identity source %q answered 200 with an unparseable profile id", src.Tag)
			return nil, true, false
		}
	} else if !mcUsernameRe.MatchString(p.Name) {
		log.Printf("hasJoined: source %q answered 200 with an unusable profile name", src.Tag)
		return nil, true, false
	}
	return &p, false, false
}

func resolveHasJoinedFromSources(ctx context.Context, sources []AuthSource, username, serverID, ip string) (prof *sessionProfile, src AuthSource, failed bool, silent []string) {
	for _, src := range sources {
		p, srcFailed, srcSilent := queryHasJoinedSource(ctx, src, username, serverID, ip)
		if srcSilent {
			silent = append(silent, src.Tag)
		}
		if srcFailed {
			failed = true
			continue
		}
		if p != nil {
			return p, src, failed, silent
		}
	}
	return nil, AuthSource{}, failed, silent
}
