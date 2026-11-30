// Package png fingerprints PNG images with two independent layers:
//
//   - png.metadata: a tEXt chunk holding the token (survives anything that
//     keeps ancillary chunks).
//   - png.lsb: the token repeated across the least-significant bits of the
//     colour channels of opaque pixels, recovered by per-bit majority vote
//     (survives metadata stripping and lossless re-encoding).
package png

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	stdpng "image/png"

	"github.com/wsszdev/fileaked/internal/token"
)

// Technique names reported in scan results.
const (
	TechMetadata = "png.metadata"
	TechLSB      = "png.lsb"
)

const (
	keyword   = "FiLeaked"
	maxPixels = 64 << 20
	frameBits = token.FrameSize * 8
)

var (
	signature = []byte("\x89PNG\r\n\x1a\n")

	ErrNotPNG   = errors.New("not a valid PNG image")
	ErrAnimated = errors.New("animated PNG (APNG) is not supported")
	ErrTooLarge = errors.New("image is too large (limit 64 megapixels)")
)

// Result is the outcome of Embed.
type Result struct {
	Data       []byte
	Techniques []string
	Warnings   []string
}

type chunk struct {
	typ  string
	data []byte
}

// readChunks parses chunks after the signature. It returns what it could read
// together with an error if the stream is truncated or malformed.
func readChunks(b []byte) ([]chunk, error) {
	if !bytes.HasPrefix(b, signature) {
		return nil, ErrNotPNG
	}
	var cs []chunk
	for pos := len(signature); ; {
		if len(b)-pos < 12 {
			return cs, ErrNotPNG
		}
		n := int(binary.BigEndian.Uint32(b[pos:]))
		if n < 0 || n > len(b)-pos-12 {
			return cs, ErrNotPNG
		}
		typ := string(b[pos+4 : pos+8])
		cs = append(cs, chunk{typ, b[pos+8 : pos+8+n]})
		pos += 12 + n
		if typ == "IEND" {
			return cs, nil
		}
	}
}

func appendChunk(out []byte, typ string, data []byte) []byte {
	out = binary.BigEndian.AppendUint32(out, uint32(len(data)))
	start := len(out)
	out = append(out, typ...)
	out = append(out, data...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[start:]))
}

func textChunk(tok []byte) []byte {
	d := append([]byte(keyword), 0)
	return append(d, token.Encode(tok)...)
}

// keepAncillary lists chunks that stay valid when the pixel data is rewritten
// as 8/16-bit RGBA. Chunks tied to the old colour type (PLTE, tRNS, bKGD, hIST,
// sBIT, sPLT) are dropped on purpose.
var keepAncillary = map[string]bool{
	"gAMA": true, "cHRM": true, "sRGB": true, "iCCP": true, "pHYs": true,
	"eXIf": true, "tIME": true, "tEXt": true, "zTXt": true, "iTXt": true,
}

func isTokenText(c chunk) bool {
	return c.typ == "tEXt" && bytes.HasPrefix(c.data, append([]byte(keyword), 0))
}

func is16(img image.Image) bool {
	switch img.(type) {
	case *image.RGBA64, *image.NRGBA64, *image.Gray16:
		return true
	}
	return false
}

// toNRGBA returns a private, packed 8-bit non-premultiplied copy of img.
func toNRGBA(img image.Image) *image.NRGBA {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	switch v := img.(type) {
	case *image.NRGBA:
		for y := range b.Dy() {
			copy(dst.Pix[y*dst.Stride:y*dst.Stride+b.Dx()*4], v.Pix[y*v.Stride:])
		}
	case *image.RGBA:
		for y := range b.Dy() {
			s := v.Pix[y*v.Stride:]
			d := dst.Pix[y*dst.Stride:]
			for x := range b.Dx() {
				if s[x*4+3] == 255 {
					copy(d[x*4:x*4+4], s[x*4:x*4+4])
				} else {
					c := color.NRGBAModel.Convert(v.RGBAAt(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
					d[x*4], d[x*4+1], d[x*4+2], d[x*4+3] = c.R, c.G, c.B, c.A
				}
			}
		}
	case *image.Gray:
		for y := range b.Dy() {
			s := v.Pix[y*v.Stride:]
			d := dst.Pix[y*dst.Stride:]
			for x := range b.Dx() {
				d[x*4], d[x*4+1], d[x*4+2], d[x*4+3] = s[x], s[x], s[x], 255
			}
		}
	case *image.Paletted:
		pal := make([]color.NRGBA, len(v.Palette))
		for i, c := range v.Palette {
			pal[i] = color.NRGBAModel.Convert(c).(color.NRGBA)
		}
		for y := range b.Dy() {
			s := v.Pix[y*v.Stride:]
			d := dst.Pix[y*dst.Stride:]
			for x := range b.Dx() {
				var c color.NRGBA
				if int(s[x]) < len(pal) {
					c = pal[s[x]]
				}
				d[x*4], d[x*4+1], d[x*4+2], d[x*4+3] = c.R, c.G, c.B, c.A
			}
		}
	default:
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	}
	return dst
}

// toNRGBA64 is the 16-bit counterpart of toNRGBA.
func toNRGBA64(img image.Image) *image.NRGBA64 {
	b := img.Bounds()
	dst := image.NewNRGBA64(image.Rect(0, 0, b.Dx(), b.Dy()))
	switch v := img.(type) {
	case *image.NRGBA64:
		for y := range b.Dy() {
			copy(dst.Pix[y*dst.Stride:y*dst.Stride+b.Dx()*8], v.Pix[y*v.Stride:])
		}
	default:
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	}
	return dst
}

// plane describes where the carrier bytes live inside a pixel buffer.
type plane struct {
	pix    []byte
	stride int // bytes per row
	w, h   int
	step   int // bytes per pixel (4 or 8)
}

// usable reports whether the pixel at byte offset o is fully opaque. Only such
// pixels carry bits: editors are free to change the colour of transparent ones.
func (p plane) usable(o int) bool {
	if p.step == 4 {
		return p.pix[o+3] == 0xFF
	}
	return p.pix[o+6] == 0xFF && p.pix[o+7] == 0xFF
}

func (p plane) carrier(o, c int) int {
	if p.step == 4 {
		return o + c
	}
	return o + 2*c + 1 // low byte of each 16-bit channel
}

func (p plane) capacity() int {
	n := 0
	for y := range p.h {
		for x := range p.w {
			if p.usable(y*p.stride + x*p.step) {
				n++
			}
		}
	}
	return n * 3
}

func (p plane) write(bits []byte, total int) {
	idx := 0
	for y := 0; y < p.h && idx < total; y++ {
		for x := 0; x < p.w && idx < total; x++ {
			o := y*p.stride + x*p.step
			if !p.usable(o) {
				continue
			}
			for c := 0; c < 3 && idx < total; c++ {
				bit := bits[(idx%frameBits)/8] >> uint(7-idx%8) & 1
				i := p.carrier(o, c)
				p.pix[i] = p.pix[i]&0xFE | bit
				idx++
			}
		}
	}
}

func (p plane) read() []byte {
	out := make([]byte, 0, p.capacity()/8+1)
	var cur byte
	n := 0
	for y := range p.h {
		for x := range p.w {
			o := y*p.stride + x*p.step
			if !p.usable(o) {
				continue
			}
			for c := range 3 {
				cur = cur<<1 | p.pix[p.carrier(o, c)]&1
				if n++; n%8 == 0 {
					out = append(out, cur)
				}
			}
		}
	}
	return out
}

func planeOf(img image.Image) (plane, image.Image) {
	if is16(img) {
		n := toNRGBA64(img)
		return plane{n.Pix, n.Stride, n.Rect.Dx(), n.Rect.Dy(), 8}, n
	}
	n := toNRGBA(img)
	return plane{n.Pix, n.Stride, n.Rect.Dx(), n.Rect.Dy(), 4}, n
}

func decode(data []byte) (image.Image, error) {
	cfg, err := stdpng.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotPNG, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return nil, ErrTooLarge
	}
	img, err := stdpng.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotPNG, err)
	}
	return img, nil
}

// Embed hides tok in the PNG in data.
func Embed(data, tok []byte) (*Result, error) {
	chunks, err := readChunks(data)
	if err != nil {
		return nil, ErrNotPNG
	}
	for _, c := range chunks {
		if c.typ == "acTL" {
			return nil, ErrAnimated
		}
	}
	img, err := decode(data)
	if err != nil {
		return nil, err
	}
	p, norm := planeOf(img)
	res := &Result{Techniques: []string{TechMetadata}}

	copies := p.capacity() / frameBits
	if copies > 0 {
		p.write(token.Frame(tok), copies*frameBits)
		res.Techniques = append(res.Techniques, TechLSB)
	} else {
		res.Warnings = append(res.Warnings, "image too small for the pixel layer; only the metadata layer was written")
	}

	var enc bytes.Buffer
	if err := (&stdpng.Encoder{CompressionLevel: stdpng.DefaultCompression}).Encode(&enc, norm); err != nil {
		return nil, fmt.Errorf("png encode: %w", err)
	}
	fresh, err := readChunks(enc.Bytes())
	if err != nil || len(fresh) < 3 || fresh[0].typ != "IHDR" {
		return nil, errors.New("png encode produced an invalid stream")
	}

	grayscale := false
	if len(chunks) > 0 && chunks[0].typ == "IHDR" && len(chunks[0].data) == 13 {
		ct := chunks[0].data[9]
		grayscale = ct == 0 || ct == 4
	}

	out := make([]byte, 0, enc.Len()+len(data)/8+256)
	out = append(out, signature...)
	out = appendChunk(out, "IHDR", fresh[0].data)
	for _, c := range chunks {
		if !keepAncillary[c.typ] || isTokenText(c) || (grayscale && c.typ == "iCCP") {
			continue
		}
		out = appendChunk(out, c.typ, c.data)
	}
	out = appendChunk(out, "tEXt", textChunk(tok))
	for _, c := range fresh[1:] {
		out = appendChunk(out, c.typ, c.data)
	}
	res.Data = out
	return res, nil
}

// Extract returns every token candidate found in the PNG in data.
func Extract(data []byte) []token.Hit {
	var hits []token.Hit

	chunks, _ := readChunks(data)
	for _, c := range chunks {
		if !isTokenText(c) {
			continue
		}
		if tok, err := token.Decode(string(c.data[len(keyword)+1:])); err == nil {
			hits = append(hits, token.Hit{Token: tok, Technique: TechMetadata})
		}
	}

	if !bytes.HasPrefix(data, signature) {
		return hits
	}
	img, err := decode(data)
	if err != nil {
		return hits
	}
	p, _ := planeOf(img)
	stream := p.read()
	n := len(stream) / token.FrameSize
	if n == 0 {
		return hits
	}

	seen := map[string]bool{}
	add := func(frame []byte) {
		if tok, ok := token.ParseFrame(frame); ok && !seen[string(tok)] {
			seen[string(tok)] = true
			hits = append(hits, token.Hit{Token: tok, Technique: TechLSB})
		}
	}
	if n >= 3 {
		votes := make([]int32, frameBits)
		for c := range n {
			f := stream[c*token.FrameSize : (c+1)*token.FrameSize]
			for i := range frameBits {
				if f[i/8]>>uint(7-i%8)&1 == 1 {
					votes[i]++
				} else {
					votes[i]--
				}
			}
		}
		voted := make([]byte, token.FrameSize)
		for i, v := range votes {
			if v > 0 {
				voted[i/8] |= 0x80 >> uint(i%8)
			}
		}
		add(voted)
	}
	for c := range n {
		add(stream[c*token.FrameSize : (c+1)*token.FrameSize])
	}
	return hits
}
