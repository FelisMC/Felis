package api

import (
	"context"
	"time"

	"felis.lolicon.best/internal/backupjob"
)

var _ ScheduledBackuper = (*backupjob.Backuper)(nil)

type fakeScheduledBackuper struct {
	fakeBackuper
	err       error
	scheduled []ScheduledCandidate
}

func (f *fakeScheduledBackuper) BackupScheduled(_ context.Context, name, formerOwner string) error {
	f.scheduled = append(f.scheduled, ScheduledCandidate{Name: name, OwnerID: formerOwner})
	return f.err
}

type fakeScheduleStore struct {
	due       []ScheduledCandidate
	gotBefore time.Time
	calls     int
}

func (f *fakeScheduleStore) ScheduledBackupCandidates(_ context.Context, before time.Time) ([]ScheduledCandidate, error) {
	f.calls++
	f.gotBefore = before
	return f.due, nil
}

type fakeWorldJobs struct {
	running int
	err     error
}

func (f *fakeWorldJobs) RunningWorldJobs(context.Context) (int, error) { return f.running, f.err }
