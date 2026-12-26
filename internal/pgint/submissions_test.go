//go:build pgint

package pgint

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/submit"
)

func TestARemovedSubmissionStaysListedUntilItsArchiveIsDeleted(t *testing.T) {
	ctx := context.Background()
	subs := submit.NewPGStore(db)
	owner, other := newUser(t, "user", "sub-owner"), newUser(t, "user", "sub-other")
	create := func(id string) string {
		t.Helper()
		if _, err := subs.CreateSubmission(ctx, &submit.Submission{
			ID: id, SubmittedBy: owner.ID, DisplayName: "pack", ContextRef: id + ".tar.gz",
			Status: submit.StatusPendingReview, CreatedAt: mustNow(),
		}, 5); err != nil {
			t.Fatalf("CreateSubmission: %v", err)
		}
		t.Cleanup(func() {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM image_submissions WHERE id = $1`, id)
			_, _ = db.ExecContext(context.Background(), `DELETE FROM removed_submissions WHERE submission_id = $1`, id)
		})
		return id
	}
	listed := func(id string) bool {
		t.Helper()
		removed, err := subs.RemovedSubmissions(ctx)
		if err != nil {
			t.Fatalf("RemovedSubmissions: %v", err)
		}
		return slices.ContainsFunc(removed, func(r submit.RemovedSubmission) bool { return r.ID == id })
	}

	sfx := suffix(t)
	withdrawn, deleted := create("sub-withdrawn-"+sfx), create("sub-deleted-"+sfx)
	if ok, err := subs.DeletePendingSubmission(ctx, withdrawn, other.ID); err != nil || ok || listed(withdrawn) {
		t.Fatalf("withdrawal by another user = (%t, %v), want no removal and no entry in the list", ok, err)
	}
	if ok, err := subs.DeletePendingSubmission(ctx, withdrawn, owner.ID); err != nil || !ok || !listed(withdrawn) {
		t.Fatalf("withdrawal by the owner = (%t, %v), want a removal that is listed", ok, err)
	}
	if ok, err := subs.DeleteSubmission(ctx, deleted); err != nil || !ok || !listed(deleted) {
		t.Fatalf("DeleteSubmission = (%t, %v), want a removal that is listed", ok, err)
	}
	if err := subs.ForgetRemoved(ctx, deleted); err != nil || listed(deleted) {
		t.Fatalf("ForgetRemoved = %v, want the entry gone", err)
	}
}

func TestOnlyRecentApprovalsWithoutABuildAreStartedAgain(t *testing.T) {
	ctx := context.Background()
	subs, builds := submit.NewPGStore(db), build.NewPGStore(db)
	owner, now, sfx := newUser(t, "user", "sub-restart"), mustNow(), suffix(t)
	approve := func(name string, at time.Time) string {
		t.Helper()
		id := name + "-" + sfx
		if _, err := subs.CreateSubmission(ctx, &submit.Submission{
			ID: id, SubmittedBy: owner.ID, DisplayName: "pack", ContextRef: id + ".tar.gz",
			Status: submit.StatusPendingReview, CreatedAt: at,
		}, 5); err != nil {
			t.Fatalf("CreateSubmission: %v", err)
		}
		t.Cleanup(func() {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM image_builds WHERE context_ref = $1`, id+".tar.gz")
			_, _ = db.ExecContext(context.Background(), `DELETE FROM image_submissions WHERE id = $1`, id)
		})
		digest := strings.Repeat("a", 64)
		if ok, err := subs.SetContextDigest(ctx, id, digest, at); err != nil || !ok {
			t.Fatalf("SetContextDigest = (%t, %v)", ok, err)
		}
		if ok, err := subs.ApproveSubmission(ctx, id, "admin", "registry.test:5000/pgint/"+id+":latest", digest, at); err != nil || !ok {
			t.Fatalf("ApproveSubmission = (%t, %v)", ok, err)
		}
		return id
	}

	lost := approve("sub-lost", now.Add(-time.Hour))
	old := approve("sub-old", now.Add(-48*time.Hour))
	building := approve("sub-building", now.Add(-time.Hour))
	if err := builds.CreateBuild(ctx, &build.Build{
		ID: "bld-" + building, ImageRef: "registry.test:5000/pgint/" + building + ":latest", Status: build.StatusPending,
		ContextRef: building + ".tar.gz", RequestedBy: "admin", CreatedAt: now,
	}); err != nil {
		t.Fatalf("CreateBuild: %v", err)
	}
	linked := approve("sub-linked", now.Add(-time.Hour))
	if err := subs.LinkBuild(ctx, linked, "bld-"+linked); err != nil {
		t.Fatalf("LinkBuild: %v", err)
	}

	found, err := subs.ApprovedWithoutBuild(ctx, now.Add(-24*time.Hour), now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("ApprovedWithoutBuild: %v", err)
	}
	listed := func(id string) bool {
		return slices.ContainsFunc(found, func(s submit.Submission) bool { return s.ID == id })
	}
	if !listed(lost) || listed(old) || listed(building) || listed(linked) {
		t.Fatalf("listed: lost %t, old %t, building %t, linked %t; want only the lost one", listed(lost), listed(old), listed(building), listed(linked))
	}
}
