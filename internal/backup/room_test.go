package backup

import (
	"bytes"
	"errors"
	"os"
	"testing"
)

func TestADownloadDoesNotFillTheDisk(t *testing.T) {
	dir := t.TempDir()
	avail, _, err := diskSpace(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckDownloadRoom(dir, int64(avail)); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("a download as large as the free space: %v, want ErrNoRoom", err)
	}
	if err := CheckDownloadRoom(dir, 0); err != nil {
		t.Fatalf("a download of unknown size: %v", err)
	}
}

func TestARestoreStopsAtTheReserve(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	own := func(*os.Root, string, int, int) error { return nil }
	for _, tc := range []struct {
		name string
		room *Reserve
		want error
	}{
		{"others filled the disk meanwhile", &Reserve{Dir: root.Name(), MinFree: 1}, ErrNoRoom},
		{"the world does not grow", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := readTarGz(t.Context(), bytes.NewReader(storedArchive(t)), root, 0, tc.room, own); !errors.Is(err, tc.want) {
				t.Fatalf("extraction = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRestoreLeavesATenthOfTheDiskFree(t *testing.T) {
	const gb = 1_000_000_000
	for _, tc := range []struct {
		name        string
		need, avail uint64
		refused     bool
	}{
		{"the world fits but fills the disk", 19 * gb, 20 * gb, true},
		{"the world is larger than the free space", 21 * gb, 20 * gb, true},
		{"enough stays free", 5 * gb, 20 * gb, false},
		{"a nearly full disk and a world that does not grow", 0, 5 * gb, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := restoreFits(tc.need, tc.avail, 100*gb); (err != nil) != tc.refused {
				t.Fatalf("restoreFits(%d, %d of 100 GB) = %v, want refused %v", tc.need, tc.avail, err, tc.refused)
			}
		})
	}
}
