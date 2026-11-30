// Package txt hides tokens in plain text using zero-width characters.
//
// A frame is written as U+2060 (word joiner) + one zero-width character per
// bit (U+200B = 0, U+200C = 1) + U+2060. Several copies are spread across
// the file at line ends so that excerpts keep a fingerprint.
package txt

import (
	"errors"
	"unicode"
	"unicode/utf8"

	"github.com/wsszdev/fileaked/internal/token"
)

const (
	zero  = '\u200B'
	one   = '\u200C'
	bound = '\u2060'

	// MaxCopies is the number of frames written into one file.
	MaxCopies = 8

	// Technique names the layer in scan results.
	Technique = "txt.zerowidth"
)

var (
	ErrNotUTF8   = errors.New("text file is not valid UTF-8")
	ErrNoContent = errors.New("text file has no visible content to carry a fingerprint")
)

func frame(tok []byte) string {
	f := token.Frame(tok)
	out := make([]rune, 0, 2+len(f)*8)
	out = append(out, bound)
	for _, b := range f {
		for i := 7; i >= 0; i-- {
			if b>>uint(i)&1 == 1 {
				out = append(out, one)
			} else {
				out = append(out, zero)
			}
		}
	}
	out = append(out, bound)
	return string(out)
}

func isVisible(r rune) bool {
	return !unicode.IsSpace(r) && r != zero && r != one && r != bound && r != '\uFEFF'
}

// Embed returns data with tok hidden in it, and the number of copies written.
func Embed(data, tok []byte) ([]byte, int, error) {
	if !utf8.Valid(data) {
		return nil, 0, ErrNotUTF8
	}
	// insertion points: end of visible content of each non-blank line
	var points []int
	for start := 0; start < len(data); {
		end := len(data)
		next := len(data)
		for i := start; i < len(data); i++ {
			if data[i] == '\n' {
				end, next = i, i+1
				break
			}
		}
		if end > start && data[end-1] == '\r' {
			end--
		}
		for i := start; i < end; {
			r, n := utf8.DecodeRune(data[i:end])
			if isVisible(r) {
				points = append(points, end)
				break
			}
			i += n
		}
		start = next
	}
	if len(points) == 0 {
		return nil, 0, ErrNoContent
	}
	k := min(MaxCopies, len(points))
	f := frame(tok)
	out := make([]byte, 0, len(data)+k*len(f))
	prev := 0
	for j := range k {
		idx := 0
		if k > 1 {
			idx = j * (len(points) - 1) / (k - 1)
		}
		p := points[idx]
		out = append(out, data[prev:p]...)
		out = append(out, f...)
		prev = p
	}
	out = append(out, data[prev:]...)
	return out, k, nil
}

// Extract returns every intact token frame found in data.
func Extract(data []byte) []token.Hit {
	var hits []token.Hit
	var buf [token.FrameSize]byte
	in, valid := false, false
	nbits := 0
	for i := 0; i < len(data); {
		r, n := utf8.DecodeRune(data[i:])
		i += n
		switch {
		case r == bound:
			if in && valid && nbits == token.FrameSize*8 {
				if tok, ok := token.ParseFrame(buf[:]); ok {
					hits = append(hits, token.Hit{Token: tok, Technique: Technique})
				}
			}
			in, valid, nbits = !in, true, 0
			buf = [token.FrameSize]byte{}
		case in && (r == zero || r == one):
			if nbits >= token.FrameSize*8 {
				valid = false
				continue
			}
			if r == one {
				buf[nbits/8] |= 0x80 >> uint(nbits%8)
			}
			nbits++
		default:
			in = false
		}
	}
	return hits
}
