//go:build pgint

package pgint

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/backupjob"
)

func TestSettingsCompareAndSet(t *testing.T) {
	ctx := context.Background()
	key := "auth-sources-" + suffix(t)
	defer db.ExecContext(ctx, "DELETE FROM platform_settings WHERE key=$1", key)
	first := []byte(`[{"tag":"custom","enabled":true}]`)
	next := []byte(`[{"tag":"custom","enabled":false}]`)
	if err := repo.CompareAndSetSetting(ctx, key, first, next); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("missing update = %v", err)
	}
	if err := repo.CompareAndSetSetting(ctx, key, nil, first); err != nil {
		t.Fatal(err)
	}
	if err := repo.CompareAndSetSetting(ctx, key, nil, next); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("concurrent insert = %v", err)
	}
	// jsonb equality must survive PostgreSQL's different spacing and key order.
	raw, err := repo.GetSetting(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- repo.CompareAndSetSetting(ctx, key, raw, next) }()
	}
	wg.Wait()
	close(results)
	succeeded, conflicted := 0, 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, api.ErrConflict):
			conflicted++
		default:
			t.Fatal(err)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("concurrent update: success=%d conflict=%d", succeeded, conflicted)
	}
	if err := repo.CompareAndSetSetting(ctx, key, []byte(`[ { "enabled" : false, "tag" : "custom" } ]`), first); err != nil {
		t.Fatalf("JSON equality = %v", err)
	}
}

func TestOnlyAConfirmedCopyReadsAsConfirmed(t *testing.T) {
	ctx := context.Background()
	defer db.ExecContext(ctx, "DELETE FROM platform_settings WHERE key = $1", backupjob.ConfirmedKey)
	for _, id := range []string{"bk-first", "bk-second"} {
		stored, err := repo.GetSetting(ctx, backupjob.ConfirmedKey)
		if err != nil && !errors.Is(err, api.ErrNotFound) {
			t.Fatal(err)
		}
		value, err := backupjob.WithConfirmed(stored, id, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.CompareAndSetSetting(ctx, backupjob.ConfirmedKey, stored, value); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]bool{"bk-first": true, "bk-second": true, "bk-torn": false} {
		if got, err := backupjob.Confirmed(ctx, db, id); err != nil || got != want {
			t.Errorf("Confirmed(%s) = %v, %v; want %v", id, got, err, want)
		}
	}
}

func TestSettingsSavedTogetherAreAllOrNothing(t *testing.T) {
	ctx := context.Background()
	mode, entry := "mode-"+suffix(t), "entry-"+suffix(t)
	defer db.ExecContext(ctx, "DELETE FROM platform_settings WHERE key IN ($1, $2)", mode, entry)
	opened, mine, theirs := []byte(`"opened"`), []byte(`"mine"`), []byte(`"theirs"`)
	for _, key := range []string{mode, entry} {
		if err := repo.SetSetting(ctx, key, opened); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.SetSetting(ctx, entry, theirs); err != nil {
		t.Fatal(err)
	}
	save := func(entrySeen []byte) error {
		return repo.CompareAndSetSettings(ctx,
			api.SettingChange{Key: mode, Expected: opened, Value: mine},
			api.SettingChange{Key: entry, Expected: entrySeen, Value: mine})
	}
	stored := func(key string) string {
		t.Helper()
		raw, err := repo.GetSetting(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	if err := save(opened); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("save over a newer entry policy = %v, want ErrConflict", err)
	}
	if got := stored(mode); got != string(opened) {
		t.Fatalf("the refused save still changed the mode to %s", got)
	}
	if err := save(theirs); err != nil {
		t.Fatalf("save after a reload: %v", err)
	}
	if m, e := stored(mode), stored(entry); m != string(mine) || e != string(mine) {
		t.Fatalf("after the accepted save mode=%s entry=%s, want both %s", m, e, mine)
	}
}
