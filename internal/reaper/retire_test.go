package reaper

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/placement"
)

// retiring is far from idle, so only its request makes the reaper act.
func retiring(name, owner string, del bool) Candidate {
	return Candidate{Name: name, OwnerID: owner, LastActiveAt: idleBy(Day),
		RetireRequestedAt: idleBy(time.Hour), RetireDelete: del}
}

func TestRetireReleaseArchivesThenReleases(t *testing.T) {
	r, st, cl, _ := newReaper(DefaultConfig(), retiring("alpha", "user-7", false))

	sum := mustRun(t, r)

	want := []string{"hold", "archive", "insert", "deletePVC", "release", "audit:" + ActionReleaseWorld, "unhold"}
	if !reflect.DeepEqual(st.rec.events, want) {
		t.Fatalf("call order = %v, want %v", st.rec.events, want)
	}
	if len(st.backups) != 1 || st.backups[0].reason != ReasonReleased || st.backups[0].owner != "user-7" {
		t.Fatalf("backups = %+v, want one released archive recorded against user-7", st.backups)
	}
	if want := testNow.Add(DefaultConfig().Retention); !st.backups[0].expires.Equal(want) {
		t.Fatalf("archive expires %v, want %v", st.backups[0].expires, want)
	}
	if len(st.audits) != 1 || st.audits[0].FormerOwner != "user-7" {
		t.Fatalf("audits = %+v", st.audits)
	}
	c := st.byName["alpha"]
	if c.OwnerID != "" || !c.RetireRequestedAt.IsZero() {
		t.Fatalf("after release: %+v, want no owner and no pending request", c)
	}
	if len(cl.deletedServers) != 0 || len(st.deleted) != 0 {
		t.Fatalf("a release deleted the server: %v %v", cl.deletedServers, st.deleted)
	}
	if sum.WorldsReaped != 1 || sum.Released != 1 || sum.ServersDeleted != 0 || sum.Skipped != 0 {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestRetireDeleteRemovesServerThenRow(t *testing.T) {
	r, st, cl, _ := newReaper(DefaultConfig(), retiring("beta", "user-2", true))

	sum := mustRun(t, r)

	want := []string{"hold", "archive", "insert", "deletePVC", "deleteServer", "deleteRow", "audit:" + ActionDeleteServer, "unhold"}
	if !reflect.DeepEqual(st.rec.events, want) {
		t.Fatalf("call order = %v, want %v", st.rec.events, want)
	}
	if !reflect.DeepEqual(cl.deletedServers, []string{"beta/uid-beta"}) {
		t.Fatalf("deleted servers = %v, want [beta/uid-beta]", cl.deletedServers)
	}
	if !reflect.DeepEqual(st.deleted, []string{"beta"}) || len(st.released) != 0 {
		t.Fatalf("rows deleted %v released %v", st.deleted, st.released)
	}
	if len(st.backups) != 1 || st.backups[0].reason != ReasonReleased || st.backups[0].owner != "user-2" {
		t.Fatalf("backups = %+v", st.backups)
	}
	if sum.WorldsReaped != 1 || sum.ServersDeleted != 1 || sum.Released != 0 {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestChangesDuringARunKeepTheWorld(t *testing.T) {
	cancel := func(c *Candidate) { c.RetireRequestedAt, c.RetireDelete = time.Time{}, false }
	for _, tc := range []struct {
		name    string
		archive int
		change  func(*Candidate)
	}{
		{"cancelled while an earlier server is archived", 1, cancel},
		{"cancelled while its own world is archived", 2, cancel},
		{"given to another user while its own world is archived", 2, func(c *Candidate) { c.OwnerID = "user-9" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, st, cl, ar := newReaper(DefaultConfig(), retiring("alpha", "user-1", true), retiring("beta", "user-2", true))
			ar.onArchive = func() {
				if ar.archives == tc.archive {
					tc.change(st.byName["beta"])
				}
			}
			mustRun(t, r)
			if got := cl.deletedPVCs; !reflect.DeepEqual(got, []string{"world-alpha-0"}) {
				t.Fatalf("volumes deleted: %v, want only alpha's", got)
			}
			if got := cl.deletedServers; !reflect.DeepEqual(got, []string{"alpha/uid-alpha"}) {
				t.Fatalf("servers deleted: %v, want only alpha", got)
			}
		})
	}
}

func TestDeletionRemovesEveryVolumeBeforeTheServer(t *testing.T) {
	r, st, cl, _ := newReaper(DefaultConfig(), retiring("beta", "user-2", true))
	cl.crds["beta"] = ServerCRD{PVC: "world-beta-m1", UID: "uid-beta", Moved: true}
	cl.copies = map[string][]string{"beta": {"world-beta-m1", "world-beta-f1"}}

	mustRun(t, r)
	want := []string{"hold", "archive", "insert", "deletePVC", "deletePVC", "deletePVC", "deleteServer", "deleteRow", "audit:" + ActionDeleteServer, "unhold"}
	if !reflect.DeepEqual(st.rec.events, want) {
		t.Fatalf("call order = %v, want %v", st.rec.events, want)
	}
	if got := []string{"world-beta-m1", "world-beta-0", "world-beta-f1"}; !reflect.DeepEqual(cl.deletedPVCs, got) {
		t.Fatalf("volumes deleted = %v, want %v", cl.deletedPVCs, got)
	}
}

func TestVolumesWithoutAServerGoOnlyAfterTheirRemovalStarted(t *testing.T) {
	for _, started := range []bool{true, false} {
		t.Run(fmt.Sprintf("started=%t", started), func(t *testing.T) {
			c := retiring("beta", "user-2", true)
			c.RemovalStarted = started
			r, st, cl, _ := newReaper(DefaultConfig(), c)
			delete(cl.crds, "beta")

			sum := mustRun(t, r)
			if got := len(cl.deletedPVCs) == 1 && len(st.deleted) == 1; got != started || sum.Failed() == started {
				t.Fatalf("volumes deleted %v, rows deleted %v, summary %+v", cl.deletedPVCs, st.deleted, sum)
			}
			if !started && (cl.deletePVCCalls != 0 || len(st.deleted) != 0) {
				t.Fatalf("a world without an archive was touched: %v, rows %v", cl.deletedPVCs, st.deleted)
			}
		})
	}
}

func TestAnArchiveIsReusedOnlyForTheWorldItHolds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(*fakeStore, *fakeCluster)
		archives int
	}{
		{"unchanged", func(*fakeStore, *fakeCluster) {}, 0},
		{"started since", func(_ *fakeStore, cl *fakeCluster) {
			crd := cl.crds["gamma"]
			crd.Revision = "uid-gamma/2"
			cl.crds["gamma"] = crd
		}, 1},
		{"claimed by another user", func(st *fakeStore, _ *fakeCluster) { st.byName["gamma"].OwnerID = "user-9" }, 1},
		{"asked for again", func(st *fakeStore, _ *fakeCluster) { st.byName["gamma"].RetireRequestedAt = testNow }, 1},
		{"files edited since", func(st *fakeStore, _ *fakeCluster) { st.changes++ }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, st, cl, ar := newReaper(DefaultConfig(), retiring("gamma", "user-3", false))
			st.backups = []*fakeBackup{{id: "old", server: "gamma", ref: "ref-old", reason: ReasonReleased, status: "present",
				createdAt: testNow, expires: testNow.Add(Day), sha: "sha-ref-old", mark: currentMark(t, r, "gamma")}}
			tc.change(st, cl)
			mustRun(t, r)
			if ar.archives != tc.archives || len(cl.deletedPVCs) != 1 {
				t.Fatalf("archives = %d, volumes deleted %v; want %d new archives before the deletion", ar.archives, cl.deletedPVCs, tc.archives)
			}
		})
	}
}

func TestRetireExemptServerIgnored(t *testing.T) {
	r, st, cl, ar := newReaper(DefaultConfig(), retiring("lobby", "", true))
	cl.crds["lobby"] = ServerCRD{Exempt: true, PVC: "world-lobby-0", UID: "uid-lobby"}
	sum := mustRun(t, r)
	if len(st.rec.events) != 0 || ar.archives != 0 || sum.Skipped != 0 {
		t.Fatalf("exempt server touched: events %v, summary %+v", st.rec.events, sum)
	}
}

func TestWorldOnALostNodeNeedsAConfirmationOfThisDeletion(t *testing.T) {
	lost := fmt.Errorf("%w: node \"w1\" is offline", placement.ErrNodeLost)
	deletion := retiring("zeta", "user-7", true)
	confirmed := v1alpha1.WorldLostValue(deletion.RetireRequestedAt)
	for _, tc := range []struct {
		name         string
		candidate    Candidate
		confirmation string
		archiveErr   error
		archives     int
		deleted      bool
	}{
		{"no confirmation", deletion, "", lost, 0, false},
		{"confirmation of an earlier, cancelled request", deletion, v1alpha1.WorldLostValue(deletion.RetireRequestedAt.Add(-time.Second)), lost, 0, false},
		{"release instead of deletion", retiring("zeta", "user-7", false), confirmed, lost, 0, false},
		{"archive fails while the node is online", deletion, confirmed, errors.New("upload failed"), 0, false},
		{"node returned", deletion, confirmed, nil, 1, true},
		{"confirmed loss", deletion, confirmed, lost, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, st, cl, ar := newReaper(DefaultConfig(), tc.candidate)
			crd := cl.crds["zeta"]
			crd.WorldLost = tc.confirmation
			cl.crds["zeta"] = crd
			ar.archiveErr = tc.archiveErr
			mustRun(t, r)
			if got := len(cl.deletedPVCs) == 1 && len(cl.deletedServers) == 1; got != tc.deleted || cl.deletePVCCalls > 1 {
				t.Fatalf("volumes deleted %v, servers deleted %v, want deleted=%t", cl.deletedPVCs, cl.deletedServers, tc.deleted)
			}
			if !tc.deleted && (cl.deletePVCCalls != 0 || len(cl.deletedServers) != 0) {
				t.Fatalf("the world was touched: %d volume deletions, servers %v", cl.deletePVCCalls, cl.deletedServers)
			}
			if ar.archives != tc.archives || len(st.backups) != tc.archives {
				t.Fatalf("archives = %d, recorded %d, want %d", ar.archives, len(st.backups), tc.archives)
			}
		})
	}
}

func TestRetireWaitsForTheOffsiteCopy(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RequireOffsite = true
	r, st, cl, _ := newReaper(cfg, retiring("eps", "user-6", true))
	sum := mustRun(t, r)
	if sum.AwaitingOffsite != 1 || cl.deletePVCCalls != 0 || len(cl.deletedServers) != 0 || len(st.deleted) != 0 {
		t.Fatalf("summary %+v, deletePVC %d, servers %v", sum, cl.deletePVCCalls, cl.deletedServers)
	}
}
