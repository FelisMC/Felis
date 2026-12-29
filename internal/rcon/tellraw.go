package rcon

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
)

// Tellraw is the command that shows a notice to everyone; it escapes non-ASCII as JSON Unicode so RCON implementations without UTF-8 support preserve chat text.
func Tellraw(notice string) string {
	component, _ := json.Marshal(map[string]string{"text": notice, "color": "yellow"})
	var b strings.Builder
	b.WriteString("tellraw @a ")
	for _, r := range string(component) {
		switch {
		case r < 0x80:
			b.WriteRune(r)
		case r > 0xFFFF:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}
