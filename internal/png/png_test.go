package png

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	stdpng "image/png"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/wsszdev/fileaked/internal/token"
)

func newToken(t *testing.T, rcp string) []byte {
	t.Helper()
	k, err := token.ParseKey(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := k.Seal(rcp, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func noisy(img draw.Image, seed int64, alpha func(x, y int) uint8) {
	r := rand.New(rand.NewSource(seed))
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			img.Set(x, y, color.NRGBA{uint8(r.Intn(256)), uint8(r.Intn(256)), uint8(r.Intn(256)), alpha(x, y)})
		}
	}
}

func opaque(int, int) uint8 { return 255 }

func encode(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := stdpng.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func techniques(hits []token.Hit, tok []byte) map[string]bool {
	m := map[string]bool{}
	for _, h := range hits {
		if bytes.Equal(h.Token, tok) {
			m[h.Technique] = true
		}
	}
	return m
}

// stripText removes every tEXt chunk from a PNG.
func stripText(t *testing.T, data []byte) []byte {
	t.Helper()
	cs, err := readChunks(data)
	if err != nil {
		t.Fatal(err)
	}
	out := append([]byte(nil), signature...)
	for _, c := range cs {
		if c.typ != "tEXt" {
			out = appendChunk(out, c.typ, c.data)
		}
	}
	return out
}

func TestRoundTripBothLayers(t *testing.T) {
	rgba := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	noisy(rgba, 1, opaque)
	alpha := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	noisy(alpha, 2, func(x, y int) uint8 {
		if x < 20 {
			return 0
		}
		if x < 30 {
			return 128
		}
		return 255
	})
	gray := image.NewGray(image.Rect(0, 0, 80, 60))
	for i := range gray.Pix {
		gray.Pix[i] = uint8(i * 7)
	}
	pal := image.NewPaletted(image.Rect(0, 0, 80, 60), color.Palette{color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 255, 0, 255}, color.NRGBA{0, 0, 255, 255}})
	for i := range pal.Pix {
		pal.Pix[i] = uint8(i % 3)
	}
	deep := image.NewNRGBA64(image.Rect(0, 0, 40, 40))
	for i := range deep.Pix {
		deep.Pix[i] = uint8(i*31 + i/7)
	}
	for i := 6; i < len(deep.Pix); i += 8 { // opaque alpha
		deep.Pix[i], deep.Pix[i+1] = 0xFF, 0xFF
	}

	cases := map[string]image.Image{"nrgba": rgba, "alpha": alpha, "gray": gray, "paletted": pal, "16bit": deep}
	for name, img := range cases {
		t.Run(name, func(t *testing.T) {
			tok := newToken(t, "alice")
			res, err := Embed(encode(t, img), tok)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Warnings) > 0 {
				t.Fatalf("unexpected warnings %v", res.Warnings)
			}
			got := techniques(Extract(res.Data), tok)
			if !got[TechMetadata] || !got[TechLSB] {
				t.Fatalf("layers found: %v", got)
			}
			// still a valid PNG of the same size
			cfg, err := stdpng.DecodeConfig(bytes.NewReader(res.Data))
			if err != nil || cfg.Width != img.Bounds().Dx() || cfg.Height != img.Bounds().Dy() {
				t.Fatalf("bad output image: %v %+v", err, cfg)
			}
			// pixel layer survives metadata stripping
			got = techniques(Extract(stripText(t, res.Data)), tok)
			if got[TechMetadata] || !got[TechLSB] {
				t.Fatalf("after strip, layers found: %v", got)
			}
		})
	}
}

func TestPixelsChangeByAtMostOneAndAlphaIsUntouched(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	noisy(src, 3, func(x, y int) uint8 { return uint8(200 + x) })
	res, err := Embed(encode(t, src), newToken(t, "bob"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := stdpng.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatal(err)
	}
	for y := range 50 {
		for x := range 50 {
			a := src.NRGBAAt(x, y)
			b := color.NRGBAModel.Convert(out.At(x, y)).(color.NRGBA)
			if a.A != b.A {
				t.Fatalf("alpha changed at %d,%d", x, y)
			}
			if a.A == 255 {
				for _, d := range []int{int(a.R) - int(b.R), int(a.G) - int(b.G), int(a.B) - int(b.B)} {
					if d < -1 || d > 1 {
						t.Fatalf("pixel %d,%d changed too much", x, y)
					}
				}
			} else if a != b {
				t.Fatalf("non-opaque pixel %d,%d changed", x, y)
			}
		}
	}
}

func TestMajorityVoteRepairsNoise(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 200, 200))
	noisy(img, 4, opaque)
	tok := newToken(t, "carol")
	res, err := Embed(encode(t, img), tok)
	if err != nil {
		t.Fatal(err)
	}
	dec, _ := stdpng.Decode(bytes.NewReader(res.Data))
	nr := toNRGBA(dec)
	r := rand.New(rand.NewSource(9))
	for i := range len(nr.Pix) {
		if i%4 != 3 && r.Intn(20) == 0 { // flip 5% of colour LSBs
			nr.Pix[i] ^= 1
		}
	}
	got := techniques(Extract(stripText(t, encode(t, nr))), tok)
	if !got[TechLSB] {
		t.Fatal("fingerprint not recovered from a noisy copy")
	}
}

func TestMetadataAndColourChunksArePreserved(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	noisy(img, 5, opaque)
	cs, _ := readChunks(encode(t, img))
	src := append([]byte(nil), signature...)
	src = appendChunk(src, "IHDR", cs[0].data)
	src = appendChunk(src, "pHYs", []byte{0, 0, 0x0B, 0x13, 0, 0, 0x0B, 0x13, 1})
	src = appendChunk(src, "sRGB", []byte{0})
	src = appendChunk(src, "tEXt", []byte("Author\x00Someone"))
	for _, c := range cs[1:] {
		src = appendChunk(src, c.typ, c.data)
	}
	res, err := Embed(src, newToken(t, "dave"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := readChunks(res.Data)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, c := range out {
		types = append(types, c.typ)
	}
	joined := strings.Join(types, " ")
	for _, want := range []string{"pHYs", "sRGB", "tEXt"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("lost %s chunk: %s", want, joined)
		}
	}
	if types[0] != "IHDR" || types[len(types)-1] != "IEND" || !strings.Contains(joined, "IDAT") {
		t.Fatalf("bad chunk order: %s", joined)
	}
	if !bytes.Contains(res.Data, []byte("Author\x00Someone")) {
		t.Fatal("existing text chunk lost")
	}
}

func TestTinyImageFallsBackToMetadataWithWarning(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	noisy(img, 6, opaque)
	tok := newToken(t, "erin")
	res, err := Embed(encode(t, img), tok)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || len(res.Techniques) != 1 || res.Techniques[0] != TechMetadata {
		t.Fatalf("got %+v", res)
	}
	if got := techniques(Extract(res.Data), tok); !got[TechMetadata] || got[TechLSB] {
		t.Fatalf("layers: %v", got)
	}
}

func TestFullyTransparentImageHasNoPixelLayer(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	res, err := Embed(encode(t, img), newToken(t, "x"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("expected a warning")
	}
}

func TestRejectsBadInput(t *testing.T) {
	tok := newToken(t, "frank")
	if _, err := Embed([]byte("not a png"), tok); err != ErrNotPNG {
		t.Fatalf("got %v", err)
	}
	good := encode(t, image.NewNRGBA(image.Rect(0, 0, 30, 30)))
	if _, err := Embed(good[:len(good)/2], tok); err == nil {
		t.Fatal("truncated PNG accepted")
	}
	cs, _ := readChunks(good)
	apng := append([]byte(nil), signature...)
	apng = appendChunk(apng, "IHDR", cs[0].data)
	apng = appendChunk(apng, "acTL", make([]byte, 8))
	for _, c := range cs[1:] {
		apng = appendChunk(apng, c.typ, c.data)
	}
	if _, err := Embed(apng, tok); err != ErrAnimated {
		t.Fatalf("got %v", err)
	}
}

func TestExtractFromPlainImageFindsNothing(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 300, 300))
	noisy(img, 8, opaque)
	if hits := Extract(encode(t, img)); len(hits) != 0 {
		t.Fatalf("false positive: %d hits", len(hits))
	}
	if hits := Extract([]byte("garbage")); len(hits) != 0 {
		t.Fatal("false positive on garbage")
	}
}

func TestDamagedInputNeverPanics(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	noisy(img, 7, opaque)
	seed := encode(t, img)
	tok := newToken(t, "fuzz")
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 600; i++ {
		in := append([]byte(nil), seed...)
		switch r.Intn(3) {
		case 0:
			for j := 0; j < 1+r.Intn(6); j++ {
				in[r.Intn(len(in))] = byte(r.Intn(256))
			}
		case 1:
			in = in[:r.Intn(len(in))]
		default:
			in[8+r.Intn(20)] ^= 0xFF // header area
		}
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("panic on mutated input %d: %v", i, p)
				}
			}()
			if res, err := Embed(in, tok); err == nil {
				if _, err := stdpng.Decode(bytes.NewReader(res.Data)); err != nil {
					t.Fatalf("Embed produced an undecodable PNG: %v", err)
				}
			}
			Extract(in)
		}()
	}
}
