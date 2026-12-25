package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"felis.lolicon.best/internal/nodecontrol"
)

// runningNodeTask is a platform with one task of action under way.
type runningNodeTask struct {
	NodeControl
	action nodecontrol.Action
}

func (c runningNodeTask) List(context.Context) ([]nodecontrol.Task, error) {
	return []nodecontrol.Task{{ID: "task", Request: nodecontrol.Request{Action: c.action}, State: nodecontrol.TaskStateRunning}}, nil
}

func TestOnlyTheRebuildRestoresWorldsWhileItRuns(t *testing.T) {
	const (
		rebuildPath = "/api/v1/internal/servers/survival/restore"
		ownerPath   = "/api/v1/servers/survival/restore-backup"
	)
	for _, tc := range []struct {
		name     string
		running  nodecontrol.Action
		handler  func(*API) http.Handler
		path     string
		admitted bool
	}{
		{"the rebuild during itself", nodecontrol.ActionRestoreHost, (*API).InternalHandler, rebuildPath, true},
		{"the rebuild's route during a database restore", nodecontrol.ActionDBRestore, (*API).InternalHandler, rebuildPath, false},
		{"the server's owner during the rebuild", nodecontrol.ActionRestoreHost, (*API).ExternalHandler, ownerPath, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeRepo()
			repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner1"}
			repo.backups = []fakeBackup{
				{view: BackupView{ID: "bk-1", ServerName: "survival", FormerOwner: "owner1", Status: "present", CreatedAt: time.Unix(1_699_000_000, 0)}, ref: "/backups/1.tar.gz"},
			}
			cluster, _ := lockCluster(t, stoppedServer())
			cluster.NodeMaintenanceGuard = NodeMaintenanceGuard(runningNodeTask{action: tc.running})
			restorer := &fakeRestorer{}
			a := newTestAPI(repo, cluster)
			a.Internal = okInternal{caller: CallerOps}
			a.External = staticExternal{p: &Principal{UserID: "owner1", Role: "user"}}
			a.Restorer = restorer

			w := do(tc.handler(a), "POST", tc.path, "", nil)
			if tc.admitted {
				if w.Code != http.StatusAccepted || restorer.calls != 1 {
					t.Fatalf("restore = %d %s (%d restores), want 202 and one restore", w.Code, w.Body.String(), restorer.calls)
				}
				return
			}
			if w.Code != http.StatusConflict || decodeErr(t, w) != "node_operation_busy" || restorer.calls != 0 {
				t.Fatalf("restore = %d %s (%d restores), want 409 node_operation_busy and none", w.Code, w.Body.String(), restorer.calls)
			}
		})
	}
}
