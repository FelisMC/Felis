package backupjob

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

type captureJobs struct{ got []JobParams }

func (c *captureJobs) CreateBackupJob(_ context.Context, p JobParams) error {
	c.got = append(c.got, p)
	return nil
}

func TestBackupThenRestoreChainsTheRestore(t *testing.T) {
	jobs := &captureJobs{}
	b := &Backuper{Jobs: jobs, Config: Config{Image: "img", BackupPVC: "pvc"}}
	if err := b.BackupThenRestore(context.Background(), "survival", "usr-1", "bk-1", "/backups/a.tar.gz", "deadbeef"); err != nil {
		t.Fatalf("BackupThenRestore: %v", err)
	}
	if len(jobs.got) != 1 {
		t.Fatalf("created %d jobs, want 1", len(jobs.got))
	}
	p := jobs.got[0]
	if p.RestoreRef != "/backups/a.tar.gz" || p.RestoreBackupID != "bk-1" || p.RestoreSHA256 != "deadbeef" || p.FormerOwner != "usr-1" {
		t.Errorf("params = %+v", p)
	}
	if !strings.HasPrefix(p.JobName, BackupJobName("survival")+"-") {
		t.Errorf("JobName %q", p.JobName)
	}
}

// Only the copy of a running server is ever confirmed, so any other backup would wait in vain and be lost.
func TestOnlyTheBackupOfARunningServerAwaitsConfirmation(t *testing.T) {
	ctx, jobs := context.Background(), &captureJobs{}
	b := &Backuper{Jobs: jobs, Config: Config{Image: "img", BackupPVC: "pvc"}}
	_, err := b.BackupLive(ctx, "survival", "usr-1", ReasonScheduled)
	if err := errors.Join(err, b.Backup(ctx, "survival", "usr-1"), b.BackupInBackground(ctx, "survival", "usr-1", ReasonScheduled)); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false, false} {
		job, err := BackupJob(jobs.got[i])
		if err != nil {
			t.Fatalf("BackupJob: %v", err)
		}
		args := job.Spec.Template.Spec.Containers[0].Args
		if slices.Contains(args, "--await-confirmation") != want {
			t.Errorf("args of backup %d = %v; want it to await a confirmation: %v", i, args, want)
		}
	}
}

func TestLiveBackupRecordsUnderTheIDItIsWithdrawnBy(t *testing.T) {
	jobs := &captureJobs{}
	b := &Backuper{Jobs: jobs, Config: Config{Image: "img", BackupPVC: "pvc"}}
	name, err := b.BackupLive(context.Background(), "survival", "usr-1", "")
	if err != nil {
		t.Fatalf("BackupLive: %v", err)
	}
	job, err := BackupJob(jobs.got[0])
	if err != nil {
		t.Fatalf("BackupJob: %v", err)
	}
	args := job.Spec.Template.Spec.Containers[0].Args
	if i := slices.Index(args, "--id"); i < 0 || i+1 >= len(args) || args[i+1] != BackupID(name) {
		t.Errorf("args = %v, want --id %s", args, BackupID(name))
	}
}
