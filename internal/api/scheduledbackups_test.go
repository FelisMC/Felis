package api

import (
	"context"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/reaper"
)

var _ BackgroundBackuper = (*backupjob.Backuper)(nil)

type dueServers []ScheduledCandidate

func (d dueServers) ScheduledBackupCandidates(context.Context, time.Time, bool) ([]ScheduledCandidate, error) {
	return d, nil
}

type idleJobs struct{}

func (idleJobs) RunningWorldJobs(context.Context) (int, error) { return 0, nil }

type rotatingBackuper struct {
	fakeBackuper
	started []string
}

func (b *rotatingBackuper) BackupInBackground(_ context.Context, name, _, _ string) error {
	b.started = append(b.started, name)
	return nil
}

func TestAFullStoreStillReplacesTheOldestScheduledBackup(t *testing.T) {
	repo, cl := newFakeRepo(), newFakeCluster()
	repo.backups = []fakeBackup{{view: BackupView{ID: "bk1", ServerName: "kept", Status: "present", SizeBytes: 100}}}
	for _, name := range []string{"new", "kept"} {
		repo.byName[name] = &ServerRecord{Name: name, OwnerID: "owner1"}
		cl.byName[name] = &ServerInfo{Name: name, Phase: string(v1alpha1.PhaseStopped)}
	}
	b := &rotatingBackuper{}
	a := newTestAPI(repo, cl)
	a.Backuper = b
	a.ArchivePolicy = &ArchivePolicy{Repo: repo, Host: reaper.Config{MaxLocalBytes: 100, ScheduledEvery: 24 * time.Hour, ScheduledKeep: 3}}
	s := &BackupScheduler{API: a, Store: dueServers{{Name: "new"}, {Name: "kept", Stored: 3}}, Jobs: idleJobs{}}

	if err := s.Tick(context.Background()); err != nil || !slices.Equal(b.started, []string{"kept"}) {
		t.Fatalf("scheduled backups in a full store = %v, %v; want only the server that already has all it may keep", b.started, err)
	}
}
