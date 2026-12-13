package reaper

import (
	"reflect"
	"testing"
	"time"
)

// retiring is a candidate whose owner gave it up an hour ago, a day after they
// last played: nowhere near idle, so only the request makes the reaper act.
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

func TestRetireReusesOnlyAnArchiveTakenAfterTheRequest(t *testing.T) {
	c := retiring("gamma", "user-3", false)

	r, st, _, ar := newReaper(DefaultConfig(), c)
	st.backups = append(st.backups, &fakeBackup{id: "old", server: "gamma", ref: "ref-old", reason: ReasonInactive,
		status: "present", createdAt: c.RetireRequestedAt.Add(-1), sha: "sha-ref-old"})
	mustRun(t, r)
	if ar.archives != 1 {
		t.Fatalf("archives = %d: an archive older than the request was reused", ar.archives)
	}

	r, st, _, ar = newReaper(DefaultConfig(), c)
	st.backups = append(st.backups, &fakeBackup{id: "new", server: "gamma", ref: "ref-new", reason: ReasonReleased,
		status: "present", createdAt: c.RetireRequestedAt.Add(1), sha: "sha-ref-new"})
	mustRun(t, r)
	if ar.archives != 0 {
		t.Fatalf("archives = %d: the archive taken after the request was not reused", ar.archives)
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

func TestRetireWaitsForTheOffsiteCopy(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RequireOffsite = true
	r, st, cl, _ := newReaper(cfg, retiring("eps", "user-6", true))
	sum := mustRun(t, r)
	if sum.AwaitingOffsite != 1 || cl.deletePVCCalls != 0 || len(cl.deletedServers) != 0 || len(st.deleted) != 0 {
		t.Fatalf("summary %+v, deletePVC %d, servers %v", sum, cl.deletePVCCalls, cl.deletedServers)
	}
}
