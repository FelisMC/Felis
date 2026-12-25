package fileedit

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// decodedName reads a name that is not UTF-8 as GB18030, which archives packed on Chinese Windows use.
func decodedName(name string) string {
	if utf8.ValidString(name) {
		return name
	}
	decoded, err := simplifiedchinese.GB18030.NewDecoder().String(name)
	if err != nil {
		return name
	}
	return decoded
}

// byteMark precedes the two hex digits of a byte in a shown name.
const byteMark = string(utf8.RuneError)

// shownName is a name as JSON carries it: U+FFFD and two hex digits stand for each byte that is not valid UTF-8.
func shownName(name string) string {
	var shown strings.Builder
	for len(name) > 0 {
		c, size := utf8.DecodeRuneInString(name)
		part, rest := name[:size], name[size:]
		name = rest
		// A U+FFFD in the name itself is spelled out where it would read as a mark.
		_, ambiguous := markedByte(rest)
		if c != utf8.RuneError || size > 1 && !ambiguous {
			shown.WriteString(part)
			continue
		}
		for _, b := range []byte(part) {
			fmt.Fprintf(&shown, "%s%02x", byteMark, b)
		}
	}
	return shown.String()
}

// actualPath turns a shown path back into the one on disk.
func actualPath(shown string) string {
	parts := strings.Split(shown, byteMark)
	var actual strings.Builder
	actual.WriteString(parts[0])
	for _, part := range parts[1:] {
		b, ok := markedByte(part)
		if !ok {
			actual.WriteString(byteMark + part)
			continue
		}
		actual.WriteByte(b)
		actual.WriteString(part[2:])
	}
	return actual.String()
}

// markedByte reads the hex digits at the start of s; an ASCII byte is never marked, so it cannot hide a separator.
func markedByte(s string) (byte, bool) {
	if len(s) < 2 || strings.ToLower(s[:2]) != s[:2] {
		return 0, false
	}
	b, err := strconv.ParseUint(s[:2], 16, 8)
	return byte(b), err == nil && b >= utf8.RuneSelf
}

// NameLen is how many bytes a shown name takes up on disk.
func NameLen(shown string) int { return len(actualPath(shown)) }
