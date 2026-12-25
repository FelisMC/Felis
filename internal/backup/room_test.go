package backup

import "testing"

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
