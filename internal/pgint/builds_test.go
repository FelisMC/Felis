//go:build pgint

package pgint

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"felis.lolicon.best/internal/build"
)

func TestACancelledBuildAdmitsNoImage(t *testing.T) {
	ctx := context.Background()
	builds := build.NewPGStore(db)
	start := func(id string) build.Image {
		t.Helper()
		ref := "registry.test:5000/pgint/" + id + ":latest"
		if err := builds.CreateBuild(ctx, &build.Build{
			ID: id, ImageRef: ref, Status: build.StatusPending, Dockerfile: "FROM scratch", RequestedBy: "admin", CreatedAt: mustNow(),
		}); err != nil {
			t.Fatalf("CreateBuild: %v", err)
		}
		if err := builds.SetBuildJob(ctx, id, build.BuildJobName(id)); err != nil {
			t.Fatalf("SetBuildJob: %v", err)
		}
		t.Cleanup(func() {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM image_whitelist WHERE image_ref = $1`, ref)
			_, _ = db.ExecContext(context.Background(), `DELETE FROM image_builds WHERE id = $1`, id)
		})
		return build.Image{ImageRef: ref, BuildID: id, AddedBy: "admin", AddedAt: mustNow()}
	}
	admitted := func(img build.Image) bool {
		t.Helper()
		return rowExists(t, `SELECT 1 FROM image_whitelist WHERE image_ref = $1 AND build_id = $2 AND enabled`, img.ImageRef, img.BuildID)
	}

	sfx := suffix(t)
	cancelled, published := start("bld-cancelled-"+sfx), start("bld-published-"+sfx)
	if err := builds.FinishBuild(ctx, cancelled.BuildID, build.StatusCancelled, "", mustNow()); err != nil {
		t.Fatalf("FinishBuild: %v", err)
	}
	if err := builds.AdmitBuild(ctx, cancelled); !errors.Is(err, build.ErrAlreadyTerminal) {
		t.Fatalf("AdmitBuild after the cancel = %v, want ErrAlreadyTerminal", err)
	}
	if admitted(cancelled) {
		t.Fatal("the image of a cancelled build is on the whitelist")
	}

	if err := builds.AdmitBuild(ctx, published); err != nil {
		t.Fatalf("AdmitBuild: %v", err)
	}
	if err := builds.FinishBuild(ctx, published.BuildID, build.StatusCancelled, "", mustNow()); !errors.Is(err, build.ErrAlreadyTerminal) {
		t.Fatalf("cancel after the image was admitted = %v, want ErrAlreadyTerminal", err)
	}
	if bld, err := builds.GetBuild(ctx, published.BuildID); err != nil || bld.Status != build.StatusSucceeded || !admitted(published) {
		t.Fatalf("published build = (%+v, %v), admitted %t; want a succeeded build with its image", bld, err, admitted(published))
	}
}

func TestAScanWithANULCharacterIsStored(t *testing.T) {
	ctx := context.Background()
	builds := build.NewPGStore(db)
	id := "bld-scan-" + suffix(t)
	if err := builds.CreateBuild(ctx, &build.Build{
		ID: id, ImageRef: "registry.test:5000/pgint/" + id + ":latest", Status: build.StatusPending,
		Dockerfile: "FROM scratch", RequestedBy: "admin", CreatedAt: mustNow(),
	}); err != nil {
		t.Fatalf("CreateBuild: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM image_builds WHERE id = $1`, id)
	})

	var log bytes.Buffer
	if _, err := build.WriteScanEnvelope(&log, build.ScanEnvelope{Summary: build.ScanSummary{
		Findings: []build.ScanFinding{{ID: "CVE-2021-44228", Package: "log4j-core", Installed: "2.14.0\x00"}},
	}}); err != nil {
		t.Fatalf("WriteScanEnvelope: %v", err)
	}
	env, err := build.ReadScanEnvelope(&log)
	if err != nil {
		t.Fatalf("ReadScanEnvelope: %v", err)
	}
	if err := builds.SaveScan(ctx, build.Scan{BuildID: id, Summary: env.Summary, ScannedAt: mustNow()}); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	scan, err := builds.GetScan(ctx, id)
	if err != nil || len(scan.Summary.Findings) != 1 || !strings.HasPrefix(scan.Summary.Findings[0].Installed, "2.14.0") {
		t.Fatalf("GetScan = (%+v, %v), want the finding with its version", scan, err)
	}
}
