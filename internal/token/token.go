// Package token implements the self-contained, authenticated fingerprint
// that FiLeaked hides inside files.
//
// A token carries the recipient name, a random copy ID and an issue time,
// sealed with AES-256-GCM. Because the recipient travels inside the token,
// tracing a leak needs only the key: no database, no server.
package token

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	version = 1

	// MaxRecipientBytes is the longest recipient label (UTF-8 bytes) a token holds.
	MaxRecipientBytes = 64
	// MinPassphraseLen is the shortest accepted passphrase (in characters).
	MinPassphraseLen = 12

	idLen      = 8
	nonceLen   = 12
	tagLen     = 16
	plainLen   = idLen + 8 + 1 + MaxRecipientBytes
	pbkdf2Iter = 200_000

	// Size is the exact byte length of every token. It is constant so that
	// embedded copies can be located and majority-voted without a length field.
	Size = 1 + nonceLen + plainLen + tagLen
	// EncodedLen is the length of a token in unpadded base64url.
	EncodedLen = (Size*4 + 2) / 3
)

// Errors returned by this package.
var (
	ErrBadKey   = errors.New("key must be 64 hex characters or a passphrase of at least 12 characters")
	ErrBadToken = errors.New("token is not authentic for this key")
	ErrBadInput = errors.New("invalid recipient")
)

// Info is the decrypted content of a token.
type Info struct {
	ID        string    // random identifier of this particular copy
	Recipient string    // who the copy was issued to
	Time      time.Time // when it was issued (UTC, second precision)
}

// Hit is a token candidate found inside a file, with the technique that found it.
type Hit struct {
	Token     []byte
	Technique string
}

// Key seals and opens tokens.
type Key struct {
	aead cipher.AEAD
	id   string
}

// GenerateKey returns a fresh random 256-bit key as 64 hex characters.
func GenerateKey() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// ParseKey builds a Key from 64 hex characters (used as raw key material) or
// from a passphrase (stretched with PBKDF2-HMAC-SHA256).
func ParseKey(s string) (*Key, error) {
	s = strings.TrimSpace(s)
	var raw []byte
	if len(s) == 64 {
		if b, err := hex.DecodeString(s); err == nil {
			raw = b
		}
	}
	if raw == nil {
		if utf8.RuneCountInString(s) < MinPassphraseLen {
			return nil, ErrBadKey
		}
		b, err := pbkdf2.Key(sha256.New, s, []byte("fileaked/v1/passphrase-salt"), pbkdf2Iter, 32)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	encKey, err := hkdf.Key(sha256.New, raw, nil, "fileaked/v1/aes-256-gcm", 32)
	if err != nil {
		return nil, err
	}
	idKey, err := hkdf.Key(sha256.New, raw, nil, "fileaked/v1/key-id", 4)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Key{aead: aead, id: hex.EncodeToString(idKey)}, nil
}

// ID is a short public fingerprint of the key, safe to display. It lets users
// check that two places hold the same key without revealing it.
func (k *Key) ID() string { return k.id }

// ValidateRecipient trims and checks a recipient label.
func ValidateRecipient(r string) (string, error) {
	r = strings.TrimSpace(r)
	switch {
	case r == "":
		return "", fmt.Errorf("%w: empty", ErrBadInput)
	case !utf8.ValidString(r):
		return "", fmt.Errorf("%w: %q is not valid UTF-8", ErrBadInput, r)
	case len(r) > MaxRecipientBytes:
		return "", fmt.Errorf("%w: %q is longer than %d bytes", ErrBadInput, r, MaxRecipientBytes)
	}
	for _, c := range r {
		if unicode.IsControl(c) {
			return "", fmt.Errorf("%w: %q contains control characters", ErrBadInput, r)
		}
	}
	return r, nil
}

// Seal creates a token for recipient issued at now.
func (k *Key) Seal(recipient string, now time.Time) ([]byte, Info, error) {
	recipient, err := ValidateRecipient(recipient)
	if err != nil {
		return nil, Info{}, err
	}
	var plain [plainLen]byte
	if _, err := rand.Read(plain[:idLen]); err != nil {
		return nil, Info{}, err
	}
	unix := now.Unix()
	if unix < 0 {
		unix = 0
	}
	binary.BigEndian.PutUint64(plain[idLen:], uint64(unix))
	plain[idLen+8] = byte(len(recipient))
	copy(plain[idLen+9:], recipient)

	out := make([]byte, 0, Size)
	out = append(out, version)
	out = append(out, make([]byte, nonceLen)...)
	if _, err := rand.Read(out[1 : 1+nonceLen]); err != nil {
		return nil, Info{}, err
	}
	nonce := append([]byte(nil), out[1:1+nonceLen]...)
	out = k.aead.Seal(out, nonce, plain[:], []byte{version})
	if len(out) != Size {
		return nil, Info{}, fmt.Errorf("token: unexpected size %d", len(out))
	}
	return out, Info{
		ID:        hex.EncodeToString(plain[:idLen]),
		Recipient: recipient,
		Time:      time.Unix(unix, 0).UTC(),
	}, nil
}

// Open authenticates and decrypts a token.
func (k *Key) Open(tok []byte) (Info, error) {
	if len(tok) != Size || tok[0] != version {
		return Info{}, ErrBadToken
	}
	plain, err := k.aead.Open(nil, tok[1:1+nonceLen], tok[1+nonceLen:], tok[:1])
	if err != nil || len(plain) != plainLen {
		return Info{}, ErrBadToken
	}
	n := int(plain[idLen+8])
	if n > MaxRecipientBytes || !utf8.Valid(plain[idLen+9:idLen+9+n]) {
		return Info{}, ErrBadToken
	}
	return Info{
		ID:        hex.EncodeToString(plain[:idLen]),
		Recipient: string(plain[idLen+9 : idLen+9+n]),
		Time:      time.Unix(int64(binary.BigEndian.Uint64(plain[idLen:])), 0).UTC(),
	}, nil
}

// Encode renders a token as unpadded base64url (ASCII, safe in any container).
func Encode(tok []byte) string { return base64.RawURLEncoding.EncodeToString(tok) }

// Decode parses the output of Encode.
func Decode(s string) ([]byte, error) {
	if len(s) != EncodedLen {
		return nil, ErrBadToken
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) != Size {
		return nil, ErrBadToken
	}
	return b, nil
}
