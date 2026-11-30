package pdf

import (
	"bytes"

	"github.com/wsszdev/fileaked/internal/token"
)

const (
	maxStreamScan = 64 << 20  // inflated bytes scanned per stream
	maxTotalScan  = 512 << 20 // inflated bytes scanned per file
)

var markTech = map[byte]string{
	'i': TechInfo,
	'a': TechAnnotation,
	'c': TechText,
}

// Extract returns every fingerprint marker found in the PDF in data. It
// scans raw bytes and inflated streams; it does not depend on the file's
// cross-reference data being intact.
func Extract(data []byte) []token.Hit {
	var hits []token.Hit
	scan := func(buf []byte) {
		hits = append(hits, scanMarkers(buf)...)
		// strings re-encoded as UTF-16BE contain a NUL after every character
		if bytes.IndexByte(buf, 0) >= 0 {
			hits = append(hits, scanMarkers(bytes.ReplaceAll(buf, []byte{0}, nil))...)
		}
		hits = append(hits, scanHexStrings(buf)...)
	}
	scan(data)

	budget := maxTotalScan
	for pos := 0; budget > 0; {
		i := bytes.Index(data[pos:], []byte("stream"))
		if i < 0 {
			break
		}
		i += pos
		pos = i + len("stream")
		if i >= 3 && string(data[i-3:i]) == "end" {
			continue
		}
		start := pos
		if start < len(data) && data[start] == '\r' {
			start++
		}
		if start < len(data) && data[start] == '\n' {
			start++
		} else if start == pos {
			continue // "stream" not followed by an end-of-line
		}
		end := bytes.Index(data[start:], []byte("endstream"))
		if end < 0 {
			break
		}
		body := data[start : start+end]
		pos = start + end
		if !looksZlib(body) || isImage(data, i) {
			continue
		}
		if out, err := inflateLimited(body, min(maxStreamScan, budget)); err == nil {
			budget -= len(out)
			scan(out)
		}
	}
	return hits
}

func looksZlib(b []byte) bool {
	return len(b) > 2 && b[0]&0x0F == 8 && (int(b[0])<<8|int(b[1]))%31 == 0
}

// isImage reports whether the object whose stream keyword sits at i is an
// image XObject (large, and never carries our markers).
func isImage(data []byte, i int) bool {
	lo := max(0, i-1024)
	w := data[lo:i]
	if j := bytes.LastIndex(w, []byte("obj")); j >= 0 {
		w = w[j:]
	}
	return bytes.Contains(w, []byte("/Image"))
}

func inflateLimited(b []byte, limit int) ([]byte, error) {
	out, err := inflate(b)
	if err != nil {
		return nil, err
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// scanMarkers finds "FLK<layer><encoded token>" occurrences in buf.
func scanMarkers(buf []byte) []token.Hit {
	var hits []token.Hit
	for pos := 0; ; {
		i := bytes.Index(buf[pos:], []byte("FLK"))
		if i < 0 || pos+i+markLen+token.EncodedLen > len(buf) {
			return hits
		}
		i += pos
		tech, ok := markTech[buf[i+3]]
		cand := buf[i+markLen : i+markLen+token.EncodedLen]
		if !ok || !isB64URL(cand) {
			pos = i + 3
			continue
		}
		if tok, err := token.Decode(string(cand)); err == nil {
			hits = append(hits, token.Hit{Token: tok, Technique: tech})
		}
		pos = i + markLen + token.EncodedLen
	}
}

func isB64URL(b []byte) bool {
	for _, c := range b {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// scanHexStrings decodes long <hex> strings (as written by tools that
// re-encode metadata) and scans their content.
func scanHexStrings(buf []byte) []token.Hit {
	var hits []token.Hit
	minHex := 2 * (markLen + token.EncodedLen)
	for pos := 0; pos < len(buf); {
		i := bytes.IndexByte(buf[pos:], '<')
		if i < 0 {
			break
		}
		i += pos
		j := i + 1
		nhex := 0
		for ; j < len(buf); j++ {
			c := buf[j]
			if isSpace(c) {
				continue
			}
			if hexVal(c) < 0 {
				break
			}
			nhex++
		}
		start := i + 1
		pos = max(j, i+1)
		if j < len(buf) && buf[j] == '>' && nhex >= minHex {
			dec := make([]byte, 0, nhex/2)
			hi := -1
			for _, c := range buf[start:j] {
				v := hexVal(c)
				if v < 0 {
					continue
				}
				if hi < 0 {
					hi = v
				} else {
					dec = append(dec, byte(hi<<4|v))
					hi = -1
				}
			}
			hits = append(hits, scanMarkers(bytes.ReplaceAll(dec, []byte{0}, nil))...)
		}
	}
	return hits
}
