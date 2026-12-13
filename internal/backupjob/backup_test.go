package backupjob

import (
	"context"
	"strings"
	"testing"
)

// captureJobs records every JobParams it is handed so the test can inspect the
// names the Backuper minted.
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
