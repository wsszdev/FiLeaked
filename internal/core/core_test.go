package core

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	stdpng "image/png"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/wsszdev/fileaked/internal/token"
)

func key(t *testing.T, s string) *token.Key {
	t.Helper()
	k, err := token.ParseKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func samplePDF() []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 100 100] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
		"<< /Length 8 >>\nstream\n0 0 m S\n\nendstream",
	}
	out := []byte("%PDF-1.4\n")
	var offs []int
	for i, o := range objs {
		offs = append(offs, len(out))
		out = append(out, fmt.Sprintf("%d 0 obj\n%s\nendobj\n", i+1, o)...)
	}
	x := len(out)
	out = append(out, fmt.Sprintf("xref\n0 5\n0000000000 65535 f \n")...)
	for _, o := range offs {
		out = append(out, fmt.Sprintf("%010d 00000 n \n", o)...)
	}
	return append(out, fmt.Sprintf("trailer\n<< /Size 5 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", x)...)
}

func samplePNG(t *testing.T) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 90, 90))
	r := rand.New(rand.NewSource(1))
	for i := range img.Pix {
		img.Pix[i] = uint8(r.Intn(256))
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	var b bytes.Buffer
	if err := stdpng.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func fixtures(t *testing.T) map[string][]byte {
	return map[string][]byte{
		"report.pdf": samplePDF(),
		"chart.png":  samplePNG(t),
		"memo.txt":   []byte("Top secret memo\nSecond line\nThird line\n"),
	}
}

func TestDistributeThenScanEveryFormat(t *testing.T) {
	k := key(t, strings.Repeat("ab", 32))
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for name, data := range fixtures(t) {
		t.Run(name, func(t *testing.T) {
			rcp := []string{"alice@example.com", "bob", "carol "}
			copies, err := Distribute(k, name, data, rcp, now)
			if err != nil {
				t.Fatal(err)
			}
			if len(copies) != 3 {
				t.Fatalf("got %d copies", len(copies))
			}
			seen := map[string]bool{}
			for i, c := range copies {
				if bytes.Equal(c.Data, data) {
					t.Fatal("copy is identical to the original")
				}
				if seen[c.Filename] {
					t.Fatalf("duplicate filename %s", c.Filename)
				}
				seen[c.Filename] = true
				res, err := Scan(k, c.Filename, c.Data)
				if err != nil {
					t.Fatal(err)
				}
				if len(res.Matches) != 1 || res.Foreign != 0 {
					t.Fatalf("%+v", res)
				}
				m := res.Matches[0]
				want := strings.TrimSpace(rcp[i])
				if m.Recipient != want || m.ID != c.ID || !m.Time.Equal(now) || len(m.Techniques) != len(c.Techniques) {
					t.Fatalf("match %+v vs copy %+v", m, c)
				}
			}
			// scanning the untouched original finds nothing
			res, err := Scan(k, name, data)
			if err != nil || len(res.Matches) != 0 || res.Foreign != 0 {
				t.Fatalf("original: %+v %v", res, err)
			}
		})
	}
}

func TestScanWithWrongKeyReportsForeignMarkers(t *testing.T) {
	k1, k2 := key(t, strings.Repeat("ab", 32)), key(t, strings.Repeat("cd", 32))
	for name, data := range fixtures(t) {
		copies, err := Distribute(k1, name, data, []string{"x"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		res, err := Scan(k2, name, copies[0].Data)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Matches) != 0 || res.Foreign != 1 {
			t.Fatalf("%s: %+v", name, res)
		}
	}
}

func TestDistributeRefusesAlreadyFingerprintedInput(t *testing.T) {
	k := key(t, strings.Repeat("ab", 32))
	for name, data := range fixtures(t) {
		first, err := Distribute(k, name, data, []string{"alice"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, err = Distribute(k, name, first[0].Data, []string{"bob"}, time.Now())
		var ce *Error
		if !errors.As(err, &ce) || ce.Code != CodeAlreadyMarked {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

func TestScanReportsEveryRevisionNewestFirst(t *testing.T) {
	k := key(t, strings.Repeat("ab", 32))
	pdfData := samplePDF()
	// two different recipients stamped one after another (bypassing the guard)
	t1, _, _ := k.Seal("first", time.Unix(1000, 0))
	t2, _, _ := k.Seal("second", time.Unix(2000, 0))
	for _, tk := range [][]byte{t1, t2} {
		out, _, _, err := embedForTest(pdfData, tk)
		if err != nil {
			t.Fatal(err)
		}
		pdfData = out
	}
	res, err := Scan(k, "x.pdf", pdfData)
	if err != nil || len(res.Matches) != 2 || res.Matches[0].Recipient != "second" || res.Matches[1].Recipient != "first" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestErrorCodes(t *testing.T) {
	k := key(t, strings.Repeat("ab", 32))
	code := func(err error) string {
		var ce *Error
		if errors.As(err, &ce) {
			return ce.Code
		}
		return "?"
	}
	now := time.Now()
	cases := []struct {
		name, file string
		data       []byte
		rcp        []string
		want       string
	}{
		{"empty file", "a.txt", nil, []string{"x"}, CodeEmpty},
		{"unsupported", "a.zip", []byte("PK\x03\x04"), []string{"x"}, CodeUnsupported},
		{"binary txt", "a.txt", []byte("a\x00b"), []string{"x"}, CodeUnsupported},
		{"no recipients", "a.txt", []byte("hi"), []string{"  ", ""}, CodeBadRecipient},
		{"empty list", "a.txt", []byte("hi"), nil, CodeNoRecipients},
		{"long recipient", "a.txt", []byte("hi"), []string{strings.Repeat("r", 65)}, CodeBadRecipient},
		{"bad pdf", "a.pdf", []byte("%PDF-1.4 nonsense"), []string{"x"}, CodeInvalidFile},
		{"bad png", "a.png", []byte("\x89PNG\r\n\x1a\nxx"), []string{"x"}, CodeInvalidFile},
		{"blank text", "a.txt", []byte("  \n"), []string{"x"}, CodeInvalidFile},
		{"latin1 text", "a.txt", []byte("caf\xe9"), []string{"x"}, CodeUnsupported},
	}
	for _, c := range cases {
		_, err := Distribute(k, c.file, c.data, c.rcp, now)
		if got := code(err); got != c.want {
			t.Errorf("%s: code %q, want %q (%v)", c.name, got, c.want, err)
		}
	}
	enc := bytes.Replace(samplePDF(), []byte("/Root 1 0 R"), []byte("/Root 1 0 R /Encrypt << >>"), 1)
	if _, err := Distribute(k, "e.pdf", enc, []string{"x"}, now); code(err) != CodeEncrypted {
		t.Errorf("encrypted: %v", err)
	}
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want Kind
	}{
		{"x.PDF", samplePDF(), PDF},
		{"renamed.txt", samplePDF(), PDF},
		{"noext", []byte("\x89PNG\r\n\x1a\n...."), PNG},
		{"notes.MD", []byte("# hi"), TXT},
		{`C:\docs\a.txt`, []byte("hi"), TXT},
	}
	for _, c := range cases {
		got, err := Detect(c.name, c.data)
		if err != nil || got != c.want {
			t.Errorf("%s: %v %v", c.name, got, err)
		}
	}
}

func TestFilenames(t *testing.T) {
	used := map[string]bool{}
	a := uniqueName("report", ".pdf", "alice@example.com", used)
	b := uniqueName("report", ".pdf", "alice@example.com", used)
	c := uniqueName("report", ".pdf", "../../etc/passwd", used)
	d := uniqueName("report", ".pdf", "田中", used)
	if a != "report__alice_at_example.com.pdf" || b == a || strings.ContainsAny(c, "/\\") || d != "report__田中.pdf" {
		t.Fatalf("%q %q %q %q", a, b, c, d)
	}
}

func TestParseRecipientsDeduplicates(t *testing.T) {
	got, err := ParseRecipients([]string{"a", " a ", "b", "a"})
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
}
