package fileedit

import (
	"strings"
	"testing"
)

func TestScansDuringOperationsCountEachByteOnce(t *testing.T) {
	const mib, slack = int64(1 << 20), int64(64 << 10)
	const copyID, uploadID = "aaaaaaaaaaaa0001", "bbbbbbbbbbbb0002"
	root := t.TempDir()
	body := strings.Repeat("x", int(mib))
	for _, name := range []string{"world/a.dat", "world/b.dat", "world/c.dat", "plugins/.felis-edit-bbbbbbbbbbbb"} {
		putTransferFile(t, root, name, body)
	}
	putTransferFile(t, root, "copies/keep.txt", "keep")

	type reading struct {
		scan Result
		op   OpState
	}
	var readings []reading
	copied := exec(t, root, Request{Op: OpCopy, Paths: []string{"world"}, To: "copies", OpID: copyID, Progress: func(done, total int64) {
		op := OpState{ID: copyID, State: OpRunning, Done: done, Total: total}
		readings = append(readings, reading{exec(t, root, Request{Op: OpDiskUsage}), op})
	}})
	after := exec(t, root, Request{Op: OpDiskUsage})
	if copied.Code != "" || len(readings) == 0 || after.UsedBytes == nil {
		t.Fatalf("copy: %+v, %d scans during it, a scan after it: %+v", copied, len(readings), after)
	}
	upload := OpState{ID: uploadID, State: OpRunning, Done: mib, Total: 3 * mib}
	want := *after.UsedBytes + upload.Total - upload.Done
	for _, r := range readings {
		if r.scan.UsedBytes == nil {
			t.Fatalf("scan during the copy: %+v", r.scan)
		}
		sample := StorageSample{Staged: r.scan.Staged}
		for _, op := range []OpState{r.op, {ID: copyID, State: OpSucceeded, Result: &copied}} {
			got := *r.scan.UsedBytes + sample.uncounted(op) + sample.uncounted(upload)
			if got < want-slack || got > want+slack {
				t.Fatalf("a scan after %d copied bytes and the %s copy make %d bytes, want %d", r.op.Done, op.State, got, want)
			}
		}
	}
}
