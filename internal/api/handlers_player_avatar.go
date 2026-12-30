package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"felis.lolicon.best/internal/netguard"
)

const (
	avatarCacheMax    = 1024
	avatarCacheTTL    = time.Hour
	avatarSourcePause = time.Minute
)

var (
	avatarDownloads = make(chan struct{}, 4)
	// avatarLookups leaves most of the official per-address allowance to player logins.
	avatarLookups = newBucketSet(RateLimit{Burst: 60, PerMinute: 60}, time.Now)

	errAvatarUnavailable = newError(http.StatusServiceUnavailable, "avatar_unavailable",
		"the player's skin cannot be read at the moment").retryAfter(avatarSourcePause)
)

// publicSkinClient reaches public addresses only, because a skin address comes from the answer of a source.
var publicSkinClient = func() *http.Client {
	t := upstreamTransport.Clone()
	t.Proxy = nil
	t.DialContext = (&net.Dialer{Timeout: 5 * time.Second, Control: netguard.RefusePrivate}).DialContext
	return &http.Client{Timeout: authHTTPClient.Timeout, Transport: t, CheckRedirect: authHTTPClient.CheckRedirect}
}()

// playerHead is empty for a player without a usable skin.
type playerHead struct {
	png  []byte
	etag string
}

// avatarCache keeps rendered heads by skin address, the skins of players who never logged in here, and the hosts that recently failed.
type avatarCache struct {
	heads  expiringMap[string, playerHead]
	skins  expiringMap[uuid.UUID, string]
	paused expiringMap[string, struct{}]
}

type expiringMap[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]expiringValue[V]
}

type expiringValue[V any] struct {
	value V
	until time.Time
}

func (e *expiringMap[K, V]) get(key K, now time.Time) (V, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry := e.m[key]
	return entry.value, now.Before(entry.until)
}

func (e *expiringMap[K, V]) put(key K, value V, until time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.m == nil || len(e.m) >= avatarCacheMax {
		e.m = map[K]expiringValue[V]{}
	}
	e.m[key] = expiringValue[V]{value, until}
}

func (a *API) handlePlayerAvatar(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("mc_uuid"))
	if err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "mc_uuid must be a UUID"))
		return
	}
	head, err := a.playerHead(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "private, max-age=600")
	if head.png == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h.Set("Content-Type", "image/png")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("ETag", head.etag)
	if etagMatches(r.Header.Get("If-None-Match"), head.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(head.png)))
	_, _ = w.Write(head.png)
}

func (a *API) playerHead(ctx context.Context, id uuid.UUID) (playerHead, error) {
	sources, err := a.currentAuthSources(ctx)
	if err != nil {
		return playerHead{}, err
	}
	skin, err := a.Repo.PlayerSkin(ctx, id.String())
	if errors.Is(err, ErrNotFound) {
		skin, err = a.lookupSkin(ctx, sources, id)
	}
	if err != nil || skin == "" {
		return playerHead{}, err
	}
	return a.headOfSkin(ctx, sources, skin)
}

// lookupSkin asks the official source about a player who never logged in here; a third-party UUID does not lead back to its source.
func (a *API) lookupSkin(ctx context.Context, sources []AuthSource, id uuid.UUID) (string, error) {
	official := slices.IndexFunc(sources, func(s AuthSource) bool { return s.Identity })
	if official < 0 || id.Version() != 4 {
		return "", nil
	}
	if skin, ok := a.avatars.skins.get(id, a.now()); ok {
		return skin, nil
	}
	if ok, _ := avatarLookups.take(""); !ok {
		return "", errAvatarUnavailable
	}
	req, err := buildProfileLookupRequest(ctx, sources[official], "", id, true)
	if err != nil {
		return "", err
	}
	body, err := a.fetchForAvatar(authHTTPClient, req, 1<<16)
	if err != nil {
		return "", err
	}
	var profile sessionProfile
	if body != nil && json.Unmarshal(body, &profile) != nil {
		return "", errAvatarUnavailable
	}
	skin := skinURLOf(profile.Properties)
	a.avatars.skins.put(id, skin, a.now().Add(avatarCacheTTL))
	return skin, nil
}

func (a *API) headOfSkin(ctx context.Context, sources []AuthSource, skin string) (playerHead, error) {
	if head, ok := a.avatars.heads.get(skin, a.now()); ok {
		return head, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, skin, nil)
	if err != nil {
		return playerHead{}, err
	}
	body, err := a.fetchForAvatar(skinClient(sources, req.URL.Host), req, skinBytesMax)
	if err != nil {
		return playerHead{}, err
	}
	var head playerHead
	if image, err := renderHead(body); err == nil {
		sum := sha256.Sum256(image)
		head = playerHead{png: image, etag: `"` + hex.EncodeToString(sum[:16]) + `"`}
	}
	a.avatars.heads.put(skin, head, a.now().Add(avatarCacheTTL))
	return head, nil
}

// skinClient admits a private address only on the host of a source the Owner entered.
func skinClient(sources []AuthSource, host string) *http.Client {
	entered := func(raw string) bool {
		u, err := url.Parse(raw)
		return err == nil && u.Host == host
	}
	if host == officialSkinHost ||
		slices.ContainsFunc(sources, func(s AuthSource) bool { return entered(s.URL) || entered(s.APIURL) }) {
		return authHTTPClient
	}
	return publicSkinClient
}

// fetchForAvatar returns nil when the host has nothing at the address, and leaves a failing host alone for a while.
func (a *API) fetchForAvatar(client *http.Client, req *http.Request, limit int64) ([]byte, error) {
	ctx, host := req.Context(), req.URL.Host
	select {
	case avatarDownloads <- struct{}{}:
		defer func() { <-avatarDownloads }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if _, paused := a.avatars.paused.get(host, a.now()); paused {
		return nil, errAvatarUnavailable
	}
	body, err := fetchLimited(client, req, limit)
	if err == nil || ctx.Err() != nil {
		return body, err
	}
	log.Printf("avatars: %s: %v; not asked again for %s", host, withoutURL(err), avatarSourcePause)
	a.avatars.paused.put(host, struct{}{}, a.now().Add(avatarSourcePause))
	return nil, errAvatarUnavailable
}

func fetchLimited(client *http.Client, req *http.Request, limit int64) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer drainAndClose(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		return io.ReadAll(io.LimitReader(resp.Body, limit))
	case http.StatusNoContent, http.StatusNotFound:
		return nil, nil
	default:
		return nil, fmt.Errorf("answered %s", resp.Status)
	}
}
