package pdf

import (
	"math/rand"
	"os"
	"strconv"
	"testing"
	"time"
)

// mutate returns a damaged copy of b: random byte changes, a truncation, or a
// spliced-in duplicate chunk.
func mutate(r *rand.Rand, b []byte) []byte {
	out := append([]byte(nil), b...)
	switch r.Intn(4) {
	case 0:
		for i := 0; i < 1+r.Intn(8); i++ {
			out[r.Intn(len(out))] = byte(r.Intn(256))
		}
	case 1:
		out = out[:r.Intn(len(out))]
	case 2:
		a, c := r.Intn(len(out)), r.Intn(len(out))
		if a > c {
			a, c = c, a
		}
		out = append(out[:a], append(append([]byte(nil), out[c:]...), out[a:]...)...)
	default:
		i := r.Intn(len(out))
		out[i] = "0123456789<>[]()/ \n"[r.Intn(19)]
	}
	return out
}

// Damaged input must produce an error or a valid result, never a panic or a hang.
func TestDamagedInputNeverPanics(t *testing.T) {
	seeds := [][]byte{classicPDF(simpleObjs(), "/Info 6 0 R"), objStmPDF()}
	tok := newToken(t, "fuzz")
	r := rand.New(rand.NewSource(42))
	n := 4000
	if v, err := strconv.Atoi(os.Getenv("FILEAKED_FUZZ_N")); err == nil {
		n = v // e.g. FILEAKED_FUZZ_N=500000 for a long soak
	}
	deadline := time.Now().Add(120 * time.Second)
	for i := 0; i < n && time.Now().Before(deadline); i++ {
		in := mutate(r, seeds[i%len(seeds)])
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("panic on mutated input %d: %v\n%q", i, p, in)
				}
			}()
			if res, err := Embed(in, tok); err == nil {
				// whatever we emit must itself be readable
				if _, err := Open(res.Data); err != nil {
					t.Fatalf("Embed produced an unreadable file from input %d: %v", i, err)
				}
			}
			Extract(in)
		}()
	}
}
