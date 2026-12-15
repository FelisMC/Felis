//go:build pgint

package pgint

import (
	"context"
	"errors"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
)

func newSession(t *testing.T, userID, tag string, expires time.Time) string {
	t.Helper()
	hash := tag + "-" + suffix(t)
	if err := repo.CreateSession(context.Background(), api.NewSession{
		TokenHash: hash, UserID: userID, CreatedAt: mustNow(), ExpiresAt: expires,
		UserAgent: "agent " + tag, ClientIP: "192.0.2.1",
	}); err != nil {
		t.Fatalf("CreateSession(%s): %v", tag, err)
	}
	return hash
}

func setLastSeen(t *testing.T, hash string, at time.Time) {
	t.Helper()
	if _, err := db.Exec(`UPDATE sessions SET last_seen_at = $2 WHERE token_hash = $1`, hash, at); err != nil {
		t.Fatal(err)
	}
}

// sameMicro compares at timestamptz's microsecond precision.
func sameMicro(a, b time.Time) bool {
	d := a.Sub(b)
	return d > -time.Microsecond && d < time.Microsecond
}

func listedHashes(t *testing.T, userID string, now time.Time) []string {
	t.Helper()
	ss, err := repo.ListUserSessions(context.Background(), userID, now)
	if err != nil {
		t.Fatalf("ListUserSessions: %v", err)
	}
	var out []string
	for _, s := range ss {
		out = append(out, s.TokenHash)
	}
	return out
}

func TestSessionsRenewWithActivity(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	admin := newUser(t, "admin", "renew-admin")
	idle := newSession(t, admin.ID, "idle", now.Add(time.Hour))
	active := newSession(t, admin.ID, "active", now.Add(time.Hour))
	setLastSeen(t, idle, now.Add(-5*time.Hour))
	setLastSeen(t, active, now.Add(-time.Minute))

	if _, err := repo.SessionUser(ctx, idle, now); err != nil {
		t.Fatalf("staff session idle 5h before its expiry: %v", err)
	}
	if got := listedHashes(t, admin.ID, now); len(got) != 2 {
		t.Fatalf("admin's listed sessions = %v, want both", got)
	}

	if err := repo.TouchSession(ctx, active, now, now.Add(12*time.Hour)); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
	if _, err := repo.SessionUser(ctx, active, now.Add(11*time.Hour)); err != nil {
		t.Fatalf("session 11h after activity, past its original expiry: %v", err)
	}
	if _, err := repo.SessionUser(ctx, idle, now.Add(2*time.Hour)); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("untouched session past its expiry = %v, want ErrNotFound", err)
	}
}

func TestTouchSessionNeverMovesBack(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	u := newUser(t, "user", "touch")
	hash := newSession(t, u.ID, "touch", now.Add(time.Hour))

	later := now.Add(10 * time.Minute)
	if err := repo.TouchSession(ctx, hash, later, later.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := repo.TouchSession(ctx, hash, now, now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var seen, expires time.Time
	if err := db.QueryRow(`SELECT last_seen_at, expires_at FROM sessions WHERE token_hash = $1`, hash).Scan(&seen, &expires); err != nil {
		t.Fatal(err)
	}
	if !sameMicro(seen, later) || !sameMicro(expires, later.Add(12*time.Hour)) {
		t.Fatalf("after touches at +10m then +0: last_seen_at = %v, expires_at = %v; want %v, %v", seen, expires, later, later.Add(12*time.Hour))
	}
	if err := repo.TouchSession(ctx, "no-such-"+suffix(t), now, now.Add(time.Hour)); err != nil {
		t.Fatalf("touching an absent session: %v", err)
	}
}

func TestTouchSessionDoesNotReviveEndedSession(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	u := newUser(t, "user", "ended")
	revoked := newSession(t, u.ID, "revoked", now.Add(time.Hour))
	expired := newSession(t, u.ID, "expired", now.Add(-time.Minute))
	setLastSeen(t, revoked, now.Add(-time.Hour))
	setLastSeen(t, expired, now.Add(-time.Hour))
	if err := repo.RevokeSession(ctx, revoked); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{revoked, expired} {
		if err := repo.TouchSession(ctx, hash, now, now.Add(12*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.SessionUser(ctx, hash, now); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("session %s after touch = %v, want ErrNotFound", hash, err)
		}
	}
}

func TestRevokeUserSessionOnlyEndsThatUsersSession(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	steve := newUser(t, "user", "rv-steve")
	alex := newUser(t, "user", "rv-alex")
	alexs := newSession(t, alex.ID, "alex", now.Add(time.Hour))
	expired := newSession(t, alex.ID, "expired", now.Add(-time.Minute))

	if err := repo.RevokeUserSession(ctx, steve.ID, alexs); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("revoke alex's session as steve = %v, want ErrNotFound", err)
	}
	if _, err := repo.SessionUser(ctx, alexs, now); err != nil {
		t.Fatalf("alex's session after steve's attempt: %v", err)
	}
	if err := repo.RevokeUserSession(ctx, alex.ID, alexs); err != nil {
		t.Fatalf("revoke alex's session as alex: %v", err)
	}
	if _, err := repo.SessionUser(ctx, alexs, now); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("revoked session still resolves: %v", err)
	}
	if err := repo.RevokeUserSession(ctx, alex.ID, alexs); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("revoking it again = %v, want ErrNotFound", err)
	}
	if err := repo.RevokeUserSession(ctx, alex.ID, expired); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("revoking an expired session = %v, want ErrNotFound", err)
	}
}
