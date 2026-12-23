//go:build pgint

package pgint

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
)

func challengeRows(t *testing.T, userID, purpose string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM webauthn_challenges WHERE user_id = $1 AND purpose = $2`,
		userID, purpose).Scan(&n); err != nil {
		t.Fatalf("count challenges: %v", err)
	}
	return n
}

func TestPasskeyChallengeByUserUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	const reg = "passkey_register"
	now := mustNow()
	for round := 0; round < 5; round++ {
		u := newUser(t, "user", "pk-race")
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = repo.CreatePasskeyChallenge(ctx, "race-"+suffix(t), u.ID, reg, []byte("s"), now.Add(5*time.Minute))
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: begin %d: %v", round, i, err)
			}
		}
		if n := challengeRows(t, u.ID, reg); n != 1 {
			t.Fatalf("round %d: rows after 8 racing begins = %d, want 1", round, n)
		}

		won, lost := 0, 0
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = repo.ConsumePasskeyChallengeByUser(ctx, u.ID, reg, now)
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			switch {
			case err == nil:
				won++
			case errors.Is(err, api.ErrPasskeyChallengeInvalid):
				lost++
			default:
				t.Fatalf("round %d: finish %d: %v", round, i, err)
			}
		}
		if won != 1 || lost != 7 {
			t.Fatalf("round %d: racing finishes: %d redeemed, %d refused; want 1, 7", round, won, lost)
		}
	}
}

func TestLoginChallengeSourceBoundUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	now := mustNow()
	race := func(t *testing.T, begin func(i int) error) (ok, refused int) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make([]error, 64)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = begin(i)
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, api.ErrTooManyPasskeyChallenges):
				refused++
			default:
				t.Fatalf("begin %d: %v", i, err)
			}
		}
		return ok, refused
	}

	t.Run("discoverable", func(t *testing.T) {
		source := "2001:db8:" + suffix(t)[:4] + "::/48"
		t.Cleanup(func() {
			db.Exec(`DELETE FROM webauthn_discoverable_challenges WHERE source = $1`, source)
		})
		ok, refused := race(t, func(int) error {
			return repo.CreateDiscoverableChallenge(ctx, "drace-"+suffix(t), source, []byte("s"), now, now.Add(5*time.Minute))
		})
		var stored int
		if err := db.QueryRow(`SELECT count(*) FROM webauthn_discoverable_challenges WHERE source = $1`, source).Scan(&stored); err != nil {
			t.Fatalf("count: %v", err)
		}
		if ok != 32 || refused != 32 || stored != 32 {
			t.Fatalf("64 racing begins: %d stored, %d refused, %d rows; want 32, 32, 32", ok, refused, stored)
		}
	})

	t.Run("email-first", func(t *testing.T) {
		u := newUser(t, "user", "pk-login-race")
		source := "203.0.113." + suffix(t)
		ok, refused := race(t, func(int) error {
			return repo.AddPasskeyLoginChallenge(ctx, "lrace-"+suffix(t), u.ID, "passkey_login", source, "c-"+suffix(t), []byte("s"), now, now.Add(5*time.Minute))
		})
		var stored int
		if err := db.QueryRow(`SELECT count(*) FROM webauthn_challenges WHERE source = $1`, source).Scan(&stored); err != nil {
			t.Fatalf("count: %v", err)
		}
		if ok != 32 || refused != 32 || stored != 32 {
			t.Fatalf("64 racing begins: %d stored, %d refused, %d rows; want 32, 32, 32", ok, refused, stored)
		}
	})

	t.Run("no account", func(t *testing.T) {
		source := "198.51.100." + suffix(t)
		live := func() (n int) {
			t.Helper()
			if err := db.QueryRow(`SELECT count(*) FROM webauthn_challenges WHERE source = $1 AND user_id IS NULL`, source).Scan(&n); err != nil {
				t.Fatalf("count: %v", err)
			}
			return n
		}
		add := func(at time.Time) {
			t.Helper()
			if err := repo.AddPasskeyLoginChallenge(ctx, "none-"+suffix(t), "", "passkey_login", source, "c-"+suffix(t), []byte("s"), at, at.Add(5*time.Minute)); err != nil {
				t.Fatalf("AddPasskeyLoginChallenge without an account: %v", err)
			}
		}
		add(now)
		add(now)
		if n := live(); n != 2 {
			t.Fatalf("rows without an account = %d, want 2", n)
		}
		add(now.Add(10 * time.Minute))
		if n := live(); n != 1 {
			t.Fatalf("rows after the first two expired = %d, want 1", n)
		}
	})

	t.Run("discoverable finish", func(t *testing.T) {
		id := "dfin-" + suffix(t)
		if err := repo.CreateDiscoverableChallenge(ctx, id, "pgint-fin-"+suffix(t), []byte("s"), now, now.Add(5*time.Minute)); err != nil {
			t.Fatalf("begin: %v", err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = repo.ConsumeDiscoverableChallenge(ctx, id, now)
			}(i)
		}
		wg.Wait()
		won, lost := 0, 0
		for i, err := range errs {
			switch {
			case err == nil:
				won++
			case errors.Is(err, api.ErrPasskeyChallengeInvalid):
				lost++
			default:
				t.Fatalf("finish %d: %v", i, err)
			}
		}
		if won != 1 || lost != 7 {
			t.Fatalf("racing finishes: %d redeemed, %d refused; want 1, 7", won, lost)
		}
	})
}
