package offsite

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Wire format: magic, 7-byte nonce prefix, then AES-256-GCM segments using prefix||uint32(index)||last to detect reordering and truncation; FELISOS2 also binds the object key.
const (
	magic       = "FELISOS1"
	magicV2     = "FELISOS2"
	prefixSize  = 7
	segmentSize = 64 << 10
	headerSize  = len(magic) + prefixSize
	// AES-256 key length
	KeySize = 32
)

// ErrAuth covers incorrect keys and corrupted encrypted segments.
var ErrAuth = errors.New("offsite: object does not decrypt with this key (wrong key, or the object is damaged)")

func NewKey() string {
	k := make([]byte, KeySize)
	rand.Read(k)
	return base64.StdEncoding.EncodeToString(k)
}

// ParseKey accepts standard base64 of exactly 32 bytes.
func ParseKey(s string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(k) != KeySize {
		return nil, fmt.Errorf("offsite: the key must be %d random bytes in base64 (generate one with `felis offsite keygen`)", KeySize)
	}
	return k, nil
}

// KeyID identifies encryption keys in status and logs without revealing key material.
func KeyID(key []byte) string {
	h := sha256.Sum256(append([]byte("felis-offsite-key-id\x00"), key...))
	return hex.EncodeToString(h[:8])
}

// SealedSize enables known-length S3 uploads that avoid oversized unknown-length buffers.
func SealedSize(n int64) int64 {
	segs := (n + segmentSize - 1) / segmentSize
	if segs == 0 {
		segs = 1
	}
	return int64(headerSize) + n + segs*16
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("offsite: key is %d bytes, want %d", len(key), KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func segmentNonce(prefix []byte, i uint32, last bool) []byte {
	n := make([]byte, 12)
	copy(n, prefix)
	binary.BigEndian.PutUint32(n[prefixSize:], i)
	if last {
		n[11] = 1
	}
	return n
}

func objectAAD(objKey string) []byte { return []byte(magicV2 + objKey) }

func EncryptObject(dst io.Writer, src io.Reader, key []byte, objKey string) error {
	if objKey == "" {
		return errors.New("offsite: empty object key")
	}
	aad := objectAAD(objKey)
	aead, err := newAEAD(key)
	if err != nil {
		return err
	}
	prefix := make([]byte, prefixSize)
	rand.Read(prefix)
	if _, err := io.WriteString(dst, magicV2); err != nil {
		return err
	}
	if _, err := dst.Write(prefix); err != nil {
		return err
	}
	in := bufio.NewReaderSize(src, segmentSize+1)
	buf := make([]byte, segmentSize)
	out := make([]byte, 0, segmentSize+aead.Overhead())
	for i := uint32(0); ; i++ {
		n, err := io.ReadFull(in, buf)
		switch {
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			err = nil
		case err != nil:
			return err
		}
		last := n < segmentSize
		if !last {
			if _, perr := in.Peek(1); errors.Is(perr, io.EOF) {
				last = true
			} else if perr != nil {
				return perr
			}
		}
		out = aead.Seal(out[:0], segmentNonce(prefix, i, last), buf[:n], aad)
		if _, err := dst.Write(out); err != nil {
			return err
		}
		if last {
			return nil
		}
		if i == ^uint32(0) {
			return errors.New("offsite: file too large to encrypt")
		}
	}
}

func DecryptObject(dst io.Writer, src io.Reader, key []byte, objKey string) error {
	aead, err := newAEAD(key)
	if err != nil {
		return err
	}
	hdr := make([]byte, headerSize)
	_, err = io.ReadFull(src, hdr)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return damaged("offsite: object too short for its header")
	}
	if err != nil {
		return fmt.Errorf("offsite: read the object's header: %w", err)
	}
	var aad []byte
	switch string(hdr[:len(magic)]) {
	case magic:
		aad = []byte(magic)
	case magicV2:
		aad = objectAAD(objKey)
	default:
		return damaged("offsite: not a Felis off-site object (bad magic)")
	}
	prefix := hdr[len(magic):]
	sealed := segmentSize + aead.Overhead()
	in := bufio.NewReaderSize(src, sealed+1)
	buf := make([]byte, sealed)
	var plain []byte
	for i := uint32(0); ; i++ {
		n, err := io.ReadFull(in, buf)
		switch {
		case errors.Is(err, io.EOF):
			return damaged("offsite: object is cut short after %d segments", i)
		case errors.Is(err, io.ErrUnexpectedEOF):
			err = nil
		case err != nil:
			return err
		}
		last := n < sealed
		if !last {
			if _, perr := in.Peek(1); errors.Is(perr, io.EOF) {
				last = true
			} else if perr != nil {
				return perr
			}
		}
		plain, err = aead.Open(plain[:0], segmentNonce(prefix, i, last), buf[:n], aad)
		if err != nil {
			return ErrAuth
		}
		if _, err := dst.Write(plain); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}
