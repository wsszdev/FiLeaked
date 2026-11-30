package token

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func mustKey(t *testing.T, s string) *Key {
	t.Helper()
	k, err := ParseKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpenRoundTrip(t *testing.T) {
	hexKey, _ := GenerateKey()
	k := mustKey(t, hexKey)
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	for _, rcp := range []string{"alice@example.com", "Zoë 田中", strings.Repeat("a", MaxRecipientBytes)} {
		tok, info, err := k.Seal(rcp, now)
		if err != nil {
			t.Fatalf("%q: %v", rcp, err)
		}
		if len(tok) != Size {
			t.Fatalf("token size %d, want %d", len(tok), Size)
		}
		got, err := k.Open(tok)
		if err != nil {
			t.Fatalf("%q: %v", rcp, err)
		}
		if got != info || got.Recipient != rcp || !got.Time.Equal(now) {
			t.Fatalf("round trip mismatch: %+v vs %+v", got, info)
		}
		enc := Encode(tok)
		if len(enc) != EncodedLen {
			t.Fatalf("encoded length %d, want %d", len(enc), EncodedLen)
		}
		dec, err := Decode(enc)
		if err != nil || !bytes.Equal(dec, tok) {
			t.Fatalf("encode/decode mismatch: %v", err)
		}
	}
}

func TestTokensAreUnique(t *testing.T) {
	k := mustKey(t, strings.Repeat("ab", 32))
	a, _, _ := k.Seal("same", time.Now())
	b, _, _ := k.Seal("same", time.Now())
	if bytes.Equal(a, b) {
		t.Fatal("two tokens for the same recipient are identical")
	}
}

func TestOpenRejectsWrongKeyAndTampering(t *testing.T) {
	k1 := mustKey(t, strings.Repeat("ab", 32))
	k2 := mustKey(t, strings.Repeat("cd", 32))
	tok, _, _ := k1.Seal("bob", time.Now())
	if _, err := k2.Open(tok); err == nil {
		t.Fatal("wrong key accepted")
	}
	for i := range tok {
		bad := append([]byte(nil), tok...)
		bad[i] ^= 0x01
		if _, err := k1.Open(bad); err == nil {
			t.Fatalf("flipped bit in byte %d accepted", i)
		}
	}
	if _, err := k1.Open(tok[:Size-1]); err == nil {
		t.Fatal("short token accepted")
	}
}

func TestParseKey(t *testing.T) {
	if _, err := ParseKey("short"); err == nil {
		t.Fatal("weak passphrase accepted")
	}
	if _, err := ParseKey(strings.Repeat("zz", 32)); err != nil {
		t.Fatalf("64 non-hex chars should be a valid passphrase: %v", err)
	}
	a := mustKey(t, "correct horse battery staple")
	b := mustKey(t, "  correct horse battery staple\n")
	if a.ID() != b.ID() {
		t.Fatal("passphrase should be trimmed")
	}
	h := mustKey(t, strings.Repeat("ab", 32))
	if h.ID() == a.ID() || len(h.ID()) != 8 {
		t.Fatalf("bad key id %q", h.ID())
	}
}

func TestValidateRecipient(t *testing.T) {
	for _, bad := range []string{"", "   ", "a\nb", strings.Repeat("x", MaxRecipientBytes+1), "bad\xff"} {
		if _, err := ValidateRecipient(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if r, err := ValidateRecipient("  carol "); err != nil || r != "carol" {
		t.Errorf("got %q, %v", r, err)
	}
}

func TestFrame(t *testing.T) {
	k := mustKey(t, strings.Repeat("ab", 32))
	tok, _, _ := k.Seal("x", time.Now())
	f := Frame(tok)
	if len(f) != FrameSize {
		t.Fatalf("frame size %d", len(f))
	}
	got, ok := ParseFrame(f)
	if !ok || !bytes.Equal(got, tok) {
		t.Fatal("frame round trip failed")
	}
	f[10] ^= 1
	if _, ok := ParseFrame(f); ok {
		t.Fatal("corrupted frame accepted")
	}
}
