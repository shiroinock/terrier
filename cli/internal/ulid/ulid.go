// Package ulid makes lower-case ULIDs (26 chars, Crockford base32).
package ulid

import (
	"crypto/rand"
	"crypto/sha256"
	"time"
)

const alphabet = "0123456789abcdefghjkmnpqrstvwxyz"

func encode(ms uint64, rnd [10]byte) string {
	var out [26]byte
	// 48-bit time -> 10 chars
	for i := 9; i >= 0; i-- {
		out[i] = alphabet[ms&31]
		ms >>= 5
	}
	// 80-bit randomness -> 16 chars
	var acc uint64
	bits := 0
	idx := 10
	for _, b := range rnd {
		acc = acc<<8 | uint64(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out[idx] = alphabet[(acc>>uint(bits))&31]
			idx++
		}
		acc &= (1 << uint(bits)) - 1
	}
	return string(out[:])
}

// New returns a random ULID for time t.
func New(t time.Time) string {
	var r [10]byte
	if _, err := rand.Read(r[:]); err != nil {
		panic(err)
	}
	return encode(uint64(t.UnixMilli()), r)
}

// Deterministic returns a ULID whose time part comes from t and whose random
// part is derived from seed, so the same (t, seed) always gives the same ID.
func Deterministic(t time.Time, seed string) string {
	sum := sha256.Sum256([]byte(seed))
	var r [10]byte
	copy(r[:], sum[:10])
	return encode(uint64(t.UnixMilli()), r)
}

// Valid reports whether s looks like a lower-case ULID.
func Valid(s string) bool {
	if len(s) != 26 {
		return false
	}
	for i := 0; i < len(s); i++ {
		found := false
		for j := 0; j < len(alphabet); j++ {
			if s[i] == alphabet[j] {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
