package api

import (
	"time"
)

// frozenNow is the clock newTestAPI installs.
var frozenNow = time.Unix(1_700_000_000, 0)
