package fileedit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"regexp"
	"syscall"

	"felis.lolicon.best/internal/safeopen"
)

const (
	propsPath     = "server.properties"
	redactedValue = "<redacted by felis>"
	// quotedRedacted keeps a blanked YAML or TOML file readable for the server.
	quotedRedacted = `"` + redactedValue + `"`
)

// secretKey matches up to the value of a credential in the files of redactedPaths: a properties key, or the forwarding secret in YAML or TOML.
var secretKey = regexp.MustCompile(`^[ \t\f]*(?:(rcon\.password|forwarding-secrets)=|["']?(secret)["']?[ \t]*[:=][ \t]*)`)

// secretProperty is one line that holds a credential, cut around its value.
type secretProperty struct {
	key                  string
	before, value, after []byte
	quoted, found        bool
}

func parseSecret(line []byte) secretProperty {
	match := secretKey.FindSubmatchIndex(line)
	if match == nil {
		return secretProperty{}
	}
	start, key, quoted, blank := match[1], match[2:4], false, "\r\n"
	if key[0] < 0 {
		key, quoted, blank = match[4:6], true, " \t\r\n"
	}
	end := max(start, len(bytes.TrimRight(line, blank)))
	return secretProperty{
		key: string(line[key[0]:key[1]]), before: line[:start], value: line[start:end], after: line[end:],
		quoted: quoted, found: true,
	}
}

func (p secretProperty) redacted() bool {
	value := p.value
	if p.quoted {
		value = bytes.Trim(value, `"'`)
	}
	return p.found && string(value) == redactedValue
}

// RedactProps blanks the credentials in the text of a file that is guarded this way.
func RedactProps(content []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(content))
	for line := range propertyLines(content) {
		secret := parseSecret(line)
		if !secret.found {
			out.Write(line)
			continue
		}
		out.Write(secret.before)
		if secret.quoted {
			out.WriteString(quotedRedacted)
		} else {
			out.WriteString(redactedValue)
		}
		out.Write(secret.after)
	}
	return out.Bytes()
}

func preserveSecretProps(r *os.Root, name, target string, content []byte, expect string) ([]byte, Result) {
	restore := false
	for line := range propertyLines(content) {
		if parseSecret(line).redacted() {
			restore = true
			break
		}
	}
	if !restore {
		return content, Result{}
	}
	info, err := r.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return content, Result{}
	}
	if err != nil {
		return nil, failure(err, name)
	}
	if _, redact := NewGuard(r).Rule(info); !redact {
		return content, Result{}
	}
	f, current, err := safeopen.Regular(r, target)
	if err != nil {
		return nil, failure(err, name)
	}
	defer f.Close()
	_, redact := NewGuard(r).Rule(current)
	if !redact || !os.SameFile(info, current) {
		return nil, Result{Code: CodeConflict, Error: fmt.Sprintf("%s changed while its redacted values were being preserved", name)}
	}
	if stat, ok := current.Sys().(*syscall.Stat_t); !ok || stat.Nlink != 1 {
		return nil, Result{Code: CodeBadPath, Error: fmt.Sprintf("redacted credentials can only be preserved when %s has no hard-link aliases", name)}
	}
	if current.Size() > MaxReadBytes {
		return nil, Result{Code: CodeTooLarge, Error: fmt.Sprintf("%s is too large to preserve its redacted values", name)}
	}
	original, err := io.ReadAll(io.LimitReader(f, MaxReadBytes+1))
	if err != nil {
		return nil, failure(err, name)
	}
	if len(original) > MaxReadBytes {
		return nil, Result{Code: CodeTooLarge, Error: fmt.Sprintf("%s grew beyond the editor limit", name)}
	}
	if expect != "" && digest(original) != expect {
		return nil, Result{Code: CodeConflict, SHA256: digest(original), Error: fmt.Sprintf("%s changed since it was opened; reload it before saving", name)}
	}
	values := map[string][]byte{}
	for line := range propertyLines(original) {
		if secret := parseSecret(line); secret.found {
			values[secret.key] = secret.value
		}
	}
	var restored bytes.Buffer
	restored.Grow(len(content))
	for line := range propertyLines(content) {
		secret := parseSecret(line)
		stored, exists := values[secret.key]
		if !exists || !secret.redacted() {
			restored.Write(line)
			continue
		}
		if restored.Len()+len(secret.before)+len(stored)+len(secret.after) > MaxWriteBytes {
			return nil, Result{Code: CodeTooLarge, Error: "preserving the redacted values would exceed the editor write limit"}
		}
		restored.Write(secret.before)
		restored.Write(stored)
		restored.Write(secret.after)
	}
	if restored.Len() > MaxWriteBytes {
		return nil, Result{Code: CodeTooLarge, Error: "preserving the redacted values would exceed the editor write limit"}
	}
	return restored.Bytes(), Result{}
}

func propertyLines(content []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for remaining := content; len(remaining) > 0; {
			end := bytes.IndexAny(remaining, "\r\n")
			if end < 0 {
				yield(remaining)
				return
			}
			end++
			if remaining[end-1] == '\r' && end < len(remaining) && remaining[end] == '\n' {
				end++
			}
			if !yield(remaining[:end]) {
				return
			}
			remaining = remaining[end:]
		}
	}
}
