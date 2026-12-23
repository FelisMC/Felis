package software

import "fmt"

// JavaHeap reserves the larger of 512 MiB or a quarter of the memory limit for off-heap use, capped at half of it.
func JavaHeap(limitBytes int64) string {
	const mib = 1 << 20
	reserve := min(max(limitBytes/4, 512*mib), limitBytes/2)
	return fmt.Sprintf("%dM", max((limitBytes-reserve)/mib, 1))
}
