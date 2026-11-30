package txt

import (
	"bytes"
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

func stripInvisible(s string) string {
	return strings.NewReplacer("\u200B", "", "\u200C", "", "\u2060", "").Replace(s)
}

func TestRoundTripKeepsVisibleTextIntact(t *testing.T) {
	cases := map[string]string{
		"lf":        "Line one\nLine two\n\nLine four  \nlast",
		"crlf":      "Line one\r\nLine two\r\n\r\nLine four\r\n",
		"one line":  "hello",
		"bom":       "\uFEFFhello\nworld\n",
		"unicode":   "Grüße 田中\nمرحبا\n🙂 done\n",
		"long file": strings.Repeat("some words here\n", 500),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			tok := newToken(t, "alice")
			out, n, err := Embed([]byte(in), tok)
			if err != nil {
				t.Fatal(err)
			}
			if n < 1 {
				t.Fatal("no copies written")
			}
			if got := stripInvisible(string(out)); got != in {
				t.Fatalf("visible text changed:\n got %q\nwant %q", got, in)
			}
			hits := Extract(out)
			if len(hits) != n {
				t.Fatalf("found %d frames, wrote %d", len(hits), n)
			}
			for _, h := range hits {
				if !bytes.Equal(h.Token, tok) || h.Technique != Technique {
					t.Fatal("wrong hit")
				}
			}
		})
	}
}

func TestExcerptKeepsFingerprint(t *testing.T) {
	var sb strings.Builder
	for range 100 {
		sb.WriteString("a line of text\n")
	}
	out, n, err := Embed([]byte(sb.String()), newToken(t, "bob"))
	if err != nil || n != MaxCopies {
		t.Fatalf("n=%d err=%v", n, err)
	}
	lines := strings.Split(string(out), "\n")
	// keep only the final line that holds a frame
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "\u2060") {
			if len(Extract([]byte(lines[i]))) != 1 {
				t.Fatal("single-line excerpt lost its fingerprint")
			}
			return
		}
	}
	t.Fatal("no frame found")
}

func TestExtractIgnoresDamagedAndForeignRuns(t *testing.T) {
	tok := newToken(t, "carol")
	out, _, _ := Embed([]byte("a\nb\n"), tok)
	damaged := strings.Replace(string(out), "\u200C", "", 1)
	if got := Extract([]byte(damaged)); len(got) != 1 {
		t.Fatalf("one of two frames should survive, got %d", len(got))
	}
	noise := "x\u200B\u200C\u200Bx\u2060\u200B\u2060 plain"
	if got := Extract([]byte(noise)); len(got) != 0 {
		t.Fatal("noise produced a hit")
	}
}

func TestEmbedErrors(t *testing.T) {
	tok := newToken(t, "d")
	if _, _, err := Embed([]byte("bad \xff bytes"), tok); err != ErrNotUTF8 {
		t.Fatalf("got %v", err)
	}
	for _, in := range []string{"", "  \n\t\n", "\u200B\n"} {
		if _, _, err := Embed([]byte(in), tok); err != ErrNoContent {
			t.Fatalf("%q: got %v", in, err)
		}
	}
}
