// Package randid mints random identifiers and bearer tokens.
package randid

import (
	"crypto/rand"
	"encoding/hex"
)

// Hex returns n random bytes in lowercase hex.
func Hex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
