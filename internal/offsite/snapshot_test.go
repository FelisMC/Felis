package offsite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/dbbackup"
)

// snapshotter stands in for `felis db backup -label offsite`, writing bundles stamped with the syncer's clock.
type snapshotter struct {
	t     *testing.T
	s     *Syncer
	calls int
	err   error
}

func (sn *snapshotter) take(context.Context) error {
	sn.calls++
	if sn.err != nil {
		return sn.err
	}
	name := dbbackup.BundleName(sn.s.now(), dbbackup.LabelOffsite)
	data := dbBundleLabeled(sn.t, sn.s.now(), dbbackup.LabelOffsite, &dbbackup.Counts{Users: 3, Servers: 2}, 64)
	return os.WriteFile(filepath.Join(sn.s.DBDir, name), data, 0o600)
}

func withSnapshot(t *testing.T, s *Syncer) *snapshotter {
	sn := &snapshotter{t: t, s: s}
	s.Snapshot = sn.take
	return sn
}

func dbKeys(b *memBucket) []string {
	var keys []string
	for k := range b.objs {
		if strings.HasPrefix(k, dbDir) {
			keys = append(keys, strings.TrimSuffix(strings.TrimPrefix(k, dbDir), objExt))
		}
	}
	sort.Strings(keys)
	return keys
}

func TestSyncSnapshotsAfterCopyingWorlds(t *testing.T) {
	cat := &fakeCatalog{rows: []*row{
		{WorldBackup: WorldBackup{ID: "b1", Server: "alpha", Ref: "/a/alpha-1.tar.gz"}, status: "present"},
	}}
	s, b := newSyncer(t, cat)
	sn := withSnapshot(t, s)
	writeFile(t, s.ArchiveDir, "alpha-1.tar.gz", 100)
	daily := "felis-db-20260924T030000Z-daily.tar"
	writeFile(t, s.DBDir, daily, 50)

	res, err := s.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v (%+v)", err, res)
	}
	snap := dbbackup.BundleName(now, dbbackup.LabelOffsite)
	if sn.calls != 1 {
		t.Fatalf("snapshots taken = %d, want 1 after copying an archive", sn.calls)
	}
	if got := dbKeys(b); !slices.Equal(got, []string{daily, snap}) {
		t.Fatalf("bucket bundles = %v, want the daily and the snapshot", got)
	}
	if res.NewestDB != snap || res.RemoteDB != 2 || res.DBUploaded != 2 || res.WorldsUploaded != 1 {
		t.Fatalf("result = %+v, want the snapshot newest of 2 bundles, 2 bundles and 1 archive copied", res)
	}
	name, _, err := ChooseDB(context.Background(), b, s.Key)
	if err != nil || name != snap {
		t.Fatalf("fetch-db latest = %q, %v; want the snapshot", name, err)
	}

	if res, err := s.Run(context.Background()); err != nil || sn.calls != 1 || res.NewestDB != snap || res.RemoteDB != 2 {
		t.Fatalf("a pass that copied nothing: snapshots %d, result %+v, err %v; want no new snapshot", sn.calls, res, err)
	}

	next := now.Add(15 * time.Hour)
	s.Now = func() time.Time { return next }
	nextDaily := dbbackup.BundleName(next.Add(-time.Minute), dbbackup.LabelDaily)
	writeFile(t, s.DBDir, nextDaily, 50)
	res, err = s.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	nextSnap := dbbackup.BundleName(next, dbbackup.LabelOffsite)
	if got := dbKeys(b); !slices.Equal(got, []string{daily, snap, nextDaily, nextSnap}) || sn.calls != 2 || res.NewestDB != nextSnap {
		t.Fatalf("after the next daily: bucket %v, snapshots %d, result %+v; want a new snapshot past it, all bundles kept", got, sn.calls, res)
	}
}

func TestSyncRenewsTheSnapshotWithoutDailyBundles(t *testing.T) {
	s, b := newSyncer(t, &fakeCatalog{servers: true})
	sn := withSnapshot(t, s)
	at := now
	s.Now = func() time.Time { return at }
	for _, pass := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {23 * time.Hour, 1}, {25 * time.Hour, 2}} {
		at = now.Add(pass.after)
		res, err := s.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if sn.calls != pass.want || len(dbKeys(b)) != pass.want {
			t.Fatalf("%v after the first snapshot: %d taken, bucket %v, result %+v; want %d", pass.after, sn.calls, dbKeys(b), res, pass.want)
		}
	}
}

func TestSyncSnapshotsServersWithoutAnArchive(t *testing.T) {
	s, b := newSyncer(t, &fakeCatalog{servers: true})
	sn := withSnapshot(t, s)
	daily := "felis-db-20260924T030000Z-daily.tar"
	writeFile(t, s.DBDir, daily, 50)

	if _, err := s.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := dbKeys(b), []string{daily, dbbackup.BundleName(now, dbbackup.LabelOffsite)}; !slices.Equal(got, want) || sn.calls != 1 {
		t.Fatalf("bucket bundles = %v after %d snapshots, want %v", got, sn.calls, want)
	}
}

func TestSyncBucketKeepsBundlesOfEachLabel(t *testing.T) {
	s, b := newSyncer(t, &fakeCatalog{})
	for _, name := range []string{
		"felis-db-20260922T030000Z-daily.tar",
		"felis-db-20260923T030000Z-daily.tar",
		"felis-db-20260924T083000Z-daily.tar",
	} {
		b.objs[DBKey(name)] = []byte("daily")
	}
	for h := 4; h <= 9; h++ {
		name := dbbackup.BundleName(time.Date(2026, 9, 24, h, 0, 0, 0, time.UTC), dbbackup.LabelOffsite)
		b.objs[DBKey(name)] = []byte("snapshot")
	}
	b.objs[DBKey("felis-db-20260923T120000Z-offsite.tar")] = []byte("older than a daily")

	res, err := s.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"felis-db-20260923T030000Z-daily.tar", "felis-db-20260924T080000Z-offsite.tar",
		"felis-db-20260924T083000Z-daily.tar", "felis-db-20260924T090000Z-offsite.tar",
	}
	if got := dbKeys(b); !slices.Equal(got, want) {
		t.Fatalf("bucket bundles = %v, want %v", got, want)
	}
	if res.RemoteDB != 4 || res.DBPruned != 6 || res.NewestDB != want[3] {
		t.Fatalf("result = %+v, want 4 held, 6 pruned, the snapshot newest", res)
	}
}

func TestSyncSweepsUnrecordedWorlds(t *testing.T) {
	day := 24 * time.Hour
	rows := func() []*row {
		return []*row{
			{WorldBackup: WorldBackup{ID: "kept", Ref: "/a/kept.tar.gz"}, status: "present", offsite: now.Add(-200 * day)},
			{WorldBackup: WorldBackup{ID: "evicted", Ref: "/a/evicted.tar.gz"}, status: "deleted", expires: now.Add(day), offsite: now.Add(-100 * day)},
			// The run died after the copy and before MarkOffsite, and ExpiredRefs never lists the row that has since expired.
			{WorldBackup: WorldBackup{ID: "unmarked", Ref: "/a/unmarked.tar.gz"}, status: "deleted", expires: now.Add(-day)},
		}
	}
	ages := map[string]time.Duration{
		"worlds/kept.tar.gz.fenc":         200 * day,
		"worlds/evicted.tar.gz.fenc":      100 * day,
		"worlds/unmarked.tar.gz.fenc":     95 * day,
		"worlds/restored-old.tar.gz.fenc": 91 * day,
		"worlds/restored-new.tar.gz.fenc": 10 * day,
		"worlds/no-age.tar.gz.fenc":       0,
		"worlds/README":                   300 * day,
	}
	setup := func(t *testing.T, cat *fakeCatalog) (*Syncer, *memBucket, *bytes.Buffer) {
		s, b := newSyncer(t, cat)
		s.OrphanAfter = 90 * day
		var log bytes.Buffer
		s.Log = &log
		b.modified = map[string]time.Time{}
		for k, age := range ages {
			b.objs[k] = []byte("x")
			if age > 0 {
				b.modified[k] = now.Add(-age)
			}
		}
		return s, b, &log
	}

	s, b, log := setup(t, &fakeCatalog{rows: rows()})
	res, err := s.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	removed := slices.Sorted(slices.Values(b.removed))
	if want := []string{"worlds/restored-old.tar.gz.fenc", "worlds/unmarked.tar.gz.fenc"}; !slices.Equal(removed, want) {
		t.Fatalf("removed %v, want %v", removed, want)
	}
	if res.WorldsExpired != 2 || res.RemoteWorlds != len(ages)-2 {
		t.Fatalf("result = %+v, want 2 expired, %d left", res, len(ages)-2)
	}
	if !strings.Contains(log.String(), "2 world archives in the bucket have no backup record") {
		t.Errorf("the young unrecorded archives were not reported:\n%s", log.String())
	}

	// A database not restored yet keeps nothing: nothing is swept on it.
	s, b, _ = setup(t, &fakeCatalog{})
	if _, err := s.Run(context.Background()); err != nil || len(b.removed) != 0 {
		t.Fatalf("an empty catalog: removed %v, err %v; want nothing", b.removed, err)
	}
	s, b, _ = setup(t, &fakeCatalog{rows: rows()})
	s.OrphanAfter = 0
	if _, err := s.Run(context.Background()); err != nil || len(b.removed) != 0 {
		t.Fatalf("no OrphanAfter: removed %v, err %v; want nothing", b.removed, err)
	}
}
