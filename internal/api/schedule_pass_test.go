package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
)

// addServer adds a running server on node n1 with a task that is due now.
func (f *liveFixture) addServer(schedules *fakeSchedules, name string, step ScheduleStep) int64 {
	f.repo.byName[name] = &ServerRecord{Name: name, OwnerID: "owner1"}
	f.cl.byName[name] = &ServerInfo{Name: name, NodeName: "n1", Phase: "Running", Ready: true, DesiredState: string(v1alpha1.DesiredRunning)}
	schedules.owners[name] = "owner1"
	return schedules.put(Schedule{Server: name, OwnerID: "owner1", Steps: []ScheduleStep{step},
		Weekdays: 0x7f, Timezone: "UTC", Enabled: true, NextRunAt: new(f.a.now())})
}

// slowCluster fails to read a server after six seconds and counts the requests per server.
type slowCluster struct {
	*liveCluster
	mu    sync.Mutex
	asked map[string]int
}

func (c *slowCluster) GetServer(_ context.Context, name string) (*ServerInfo, error) {
	c.mu.Lock()
	c.asked[name]++
	c.mu.Unlock()
	time.Sleep(6 * time.Second)
	return nil, errors.New("the request timed out")
}

func TestSlowPassesReachEveryServerAndKeepServingRunsInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const waiting, passes = 40, 4
		f, schedules := newLiveFixture(), newFakeSchedules()
		slow := &slowCluster{liveCluster: f.cl, asked: map[string]int{}}
		f.a.Schedules, f.a.Cluster = schedules, slow
		for i := range waiting {
			f.addServer(schedules, fmt.Sprintf("waiting-%d", i), ScheduleStep{Type: StepCommand, Command: "list"})
		}
		restarting := schedules.rows[f.addServer(schedules, "restarting", ScheduleStep{Type: StepRestart})]
		now := f.a.now()
		restarting.RunState, restarting.RunStepAt, restarting.NextRunAt = phaseRestarting, &now, new(now.Add(24*time.Hour))

		for range passes {
			if err := f.a.RunSchedules(t.Context()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(5 * time.Second)
		}
		slow.mu.Lock()
		defer slow.mu.Unlock()
		if got := len(slow.asked) - 1; got != waiting {
			t.Errorf("%d passes reached %d of %d waiting servers", passes, got, waiting)
		}
		if got := slow.asked["restarting"]; got != passes {
			t.Errorf("the server that restarts was served in %d of %d passes", got, passes)
		}
	})
}

// failingCluster fails to read a server while err is set.
type failingCluster struct {
	*liveCluster
	err error
}

func (c *failingCluster) GetServer(ctx context.Context, name string) (*ServerInfo, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.liveCluster.GetServer(ctx, name)
}

func TestAnUnreachableClusterDoesNotCancelAScheduledBackup(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	failing := &failingCluster{f.cl, errors.New("connection refused")}
	f.a.Schedules, f.a.Cluster = schedules, failing
	id := f.addServer(schedules, "survival", ScheduleStep{Type: StepBackup})
	tick := func() {
		t.Helper()
		if err := f.a.RunSchedules(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	tick()
	tick()
	failing.err = nil
	tick()
	if got := schedules.rows[id]; len(f.backup.live) != 1 {
		t.Fatalf("backups once the cluster answered again = %v, run %q %q, want one", f.backup.live, got.LastResult, got.LastDetail)
	}
}

// unansweredRestart restarts a server and loses the answer.
type unansweredRestart struct{ *liveCluster }

func (c unansweredRestart) RestartServer(ctx context.Context, name string) error {
	return errors.Join(c.liveCluster.RestartServer(ctx, name), errors.New("the request timed out"))
}

func TestARestartWithoutAnAnswerIsNotRepeated(t *testing.T) {
	f, schedules := newLiveFixture(), newFakeSchedules()
	f.a.Schedules, f.a.Cluster = schedules, unansweredRestart{f.cl}
	id := f.addServer(schedules, "survival", ScheduleStep{Type: StepRestart})
	for range 3 {
		if err := f.a.RunSchedules(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if got := schedules.rows[id]; !slices.Equal(f.cl.retried, []string{"survival"}) || got.LastResult != ScheduleFailed {
		t.Fatalf("restarts = %v, run %q %q, want one restart and a failed run", f.cl.retried, got.LastResult, got.LastDetail)
	}
}

// noBackups reports no backup Job on any server.
type noBackups struct{ fakeJobStatus }

func (*noBackups) BackingUp(context.Context) ([]string, error) { return nil, nil }

// slowFreeze takes a second to refuse a freeze and counts the attempts.
type slowFreeze struct {
	*liveCluster
	attempts atomic.Int32
}

func (c *slowFreeze) AcquireLiveBackup(context.Context, string) (LiveFreeze, error) {
	c.attempts.Add(1)
	time.Sleep(time.Second)
	return LiveFreeze{}, ErrMaintenanceInProgress
}

func TestOnePassStartsOneLiveBackupPerNode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, schedules := newLiveFixture(), newFakeSchedules()
		slow := &slowFreeze{liveCluster: f.cl}
		f.a.Schedules, f.a.Cluster, f.a.JobStatus = schedules, slow, &noBackups{}
		for _, name := range []string{"survival", "creative"} {
			f.addServer(schedules, name, ScheduleStep{Type: StepBackup})
		}
		if err := f.a.RunSchedules(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := slow.attempts.Load(); got != 1 {
			t.Fatalf("%d backups of running servers were started side by side on one node, want 1", got)
		}
	})
}
