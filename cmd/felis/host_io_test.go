package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestParseIOPressure(t *testing.T) {
	raw := "some avg10=12.34 avg60=5.67 avg300=1.23 total=999\nfull avg10=3.21 avg60=1.00 avg300=0.20 total=100\n"
	got, ok := parseIOPressure(raw)
	if !ok || got != 12.3 {
		t.Fatalf("parseIOPressure = (%v, %v), want (12.3, true)", got, ok)
	}
	if _, ok := parseIOPressure("full avg10=1.0\n"); ok {
		t.Fatal("expected missing 'some' line to return false")
	}
	if got, ok := parseIOPressure("some avg10=140.0\n"); !ok || got != 100 {
		t.Fatalf("clamp = (%v, %v), want (100, true)", got, ok)
	}
}

func TestMountDeviceMajorMinorAndDiskstats(t *testing.T) {
	mountinfo := "28 0 0:25 / / rw,relatime shared:1 - overlay overlay rw\n" +
		"32 28 259:2 / /var/log rw - ext4 /dev/nvme0n1p1 rw\n" +
		"45 28 259:4 / /var/lib rw - xfs /dev/nvme1n1p1 rw\n"
	dev, ok := mountDeviceMajorMinor(mountinfo, "/var/lib/felis")
	if !ok || dev != "259:4" {
		t.Fatalf("mountDeviceMajorMinor = (%q, %v), want (259:4, true)", dev, ok)
	}

	diskstats := "" +
		"   7       0 loop0 100 0 0 500 0 0 0 0 0 0 0\n" +
		" 259       0 nvme0n1 100 0 1000 100 50 0 500 100 0 0 0\n" +
		" 259       1 nvme0n1p1 80 0 800 80 40 0 400 80 0 0 0\n" +
		" 259       3 nvme1n1 200 0 2000 300 100 0 1000 300 0 0 0\n" +
		" 259       4 nvme1n1p1 150 0 1500 225 50 0 500 175 0 0 0\n"

	ops, waitMs, ok := parseDiskstats(diskstats, dev)
	if !ok || ops != 200 || waitMs != 400 {
		t.Fatalf("target parseDiskstats = (%d, %d, %v), want (200, 400, true)", ops, waitMs, ok)
	}

	// Empty major/minor falls back to physical whole disks (nvme0n1 + nvme1n1), ignoring loop0 and partitions.
	ops, waitMs, ok = parseDiskstats(diskstats, "")
	if !ok || ops != 450 || waitMs != 800 {
		t.Fatalf("fallback parseDiskstats = (%d, %d, %v), want (450, 800, true)", ops, waitMs, ok)
	}
}

func TestHostIOSamplerDeltaLifecycle(t *testing.T) {
	dir := t.TempDir()
	diskPath := filepath.Join(dir, "diskstats")
	psiPath := filepath.Join(dir, "pressure")
	mountPath := filepath.Join(dir, "mountinfo")

	if err := os.WriteFile(mountPath, []byte("28 0 8:1 / / rw - ext4 /dev/sda1 rw\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(psiPath, []byte("some avg10=2.34 avg60=1.00 avg300=0.50 total=10\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(diskPath, []byte("   8       1 sda1 100 0 0 200 50 0 0 100 0 0 0 0 0 0\n"), 0600); err != nil {
		t.Fatal(err)
	}

	s := &hostIOSampler{
		nodeName:  func() string { return "host-a" },
		diskstats: diskPath,
		pressure:  psiPath,
		mountinfo: mountPath,
		dataDir:   "/var/lib",
	}

	// First tick seeds baseline: PSI is returned, latency awaits delta.
	first, err := s.sample(context.Background())
	if err != nil || len(first) != 1 || first[0].Node != "host-a" || first[0].LatencyMs != nil || first[0].PressurePct == nil || *first[0].PressurePct != 2.3 {
		t.Fatalf("first sample = %+v, err = %v", first, err)
	}

	// Second tick adds 40 reads+writes and 74ms wait -> 1.9 ms.
	if err := os.WriteFile(diskPath, []byte("   8       1 sda1 120 0 0 244 70 0 0 130 0 0 0 0 0 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	second, err := s.sample(context.Background())
	if err != nil || len(second) != 1 || second[0].LatencyMs == nil || *second[0].LatencyMs != 1.9 {
		t.Fatalf("second sample = %+v, err = %v", second, err)
	}

	// Idle tick with no counter delta reports 0.0 ms.
	third, err := s.sample(context.Background())
	if err != nil || len(third) != 1 || third[0].LatencyMs == nil || *third[0].LatencyMs != 0 {
		t.Fatalf("third sample = %+v, err = %v", third, err)
	}

	// Missing proc files yield empty slice without error.
	missing := &hostIOSampler{nodeName: func() string { return "host-a" }, diskstats: filepath.Join(dir, "none"), pressure: filepath.Join(dir, "none2"), mountinfo: filepath.Join(dir, "none3"), dataDir: "/var/lib"}
	empty, err := missing.sample(context.Background())
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing sample = %+v, err = %v", empty, err)
	}
}
