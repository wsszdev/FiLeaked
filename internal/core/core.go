// Package core ties the format codecs together: it distributes uniquely
// fingerprinted copies of a file and traces leaked files back to a recipient.
package core

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/wsszdev/fileaked/internal/pdf"
	"github.com/wsszdev/fileaked/internal/png"
	"github.com/wsszdev/fileaked/internal/token"
	"github.com/wsszdev/fileaked/internal/txt"
)

// Kind is a supported file format.
type Kind string

const (
	PDF Kind = "pdf"
	PNG Kind = "png"
	TXT Kind = "txt"
)

// Error codes: stable identifiers a UI can translate.
const (
	CodeUnsupported   = "unsupported"
	CodeEmpty         = "empty"
	CodeNoRecipients  = "no_recipients"
	CodeBadRecipient  = "bad_recipient"
	CodeAlreadyMarked = "already_fingerprinted"
	CodeEncrypted     = "encrypted_pdf"
	CodeInvalidFile   = "invalid_file"
	CodeInternal      = "internal"
)

// Error is a failure with a stable code.
type Error struct {
	Code string
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func fail(code, format string, a ...any) *Error {
	return &Error{code, fmt.Errorf(format, a...)}
}

// classify maps a codec error to a coded Error.
func classify(err error) *Error {
	var ce *Error
	switch {
	case errors.As(err, &ce):
		return ce
	case errors.Is(err, pdf.ErrEncrypted):
		return &Error{CodeEncrypted, err}
	case errors.Is(err, pdf.ErrNotPDF), errors.Is(err, pdf.ErrDamaged),
		errors.Is(err, png.ErrNotPNG), errors.Is(err, png.ErrAnimated), errors.Is(err, png.ErrTooLarge),
		errors.Is(err, txt.ErrNotUTF8), errors.Is(err, txt.ErrNoContent):
		return &Error{CodeInvalidFile, err}
	case errors.Is(err, token.ErrBadInput):
		return &Error{CodeBadRecipient, err}
	}
	return &Error{CodeInternal, err}
}

var textExts = map[string]bool{".txt": true, ".text": true, ".md": true, ".log": true}

// Detect identifies the format of a file by content (and extension for text).
func Detect(name string, data []byte) (Kind, error) {
	switch {
	case len(data) == 0:
		return "", fail(CodeEmpty, "the file is empty")
	case bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF-")):
		return PDF, nil
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return PNG, nil
	case textExts[strings.ToLower(path.Ext(baseName(name)))] && utf8.Valid(data) && bytes.IndexByte(data, 0) < 0:
		return TXT, nil
	}
	return "", fail(CodeUnsupported, "unsupported file type: use PDF, PNG or a UTF-8 text file (.txt, .md, .log)")
}

// detectForScan is lenient with text: any valid UTF-8 without NULs qualifies.
func detectForScan(name string, data []byte) (Kind, error) {
	if k, err := Detect(name, data); err == nil {
		return k, nil
	} else if len(data) == 0 {
		return "", err
	}
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		return TXT, nil
	}
	return "", fail(CodeUnsupported, "unsupported file type: use PDF, PNG or a UTF-8 text file")
}

func baseName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	return path.Base(name)
}

func extract(kind Kind, data []byte) []token.Hit {
	switch kind {
	case PDF:
		return pdf.Extract(data)
	case PNG:
		return png.Extract(data)
	default:
		return txt.Extract(data)
	}
}

// Match is one authenticated fingerprint found in a file.
type Match struct {
	ID         string
	Recipient  string
	Time       time.Time
	Techniques []string
}

// ScanResult is the outcome of Scan.
type ScanResult struct {
	Kind    Kind
	Matches []Match // newest first
	// Foreign counts fingerprint-shaped markers that did not authenticate:
	// a different key, or a tampered marker.
	Foreign int
}

// Scan looks for fingerprints created with key in a (possibly leaked) file.
func Scan(key *token.Key, name string, data []byte) (*ScanResult, error) {
	kind, err := detectForScan(name, data)
	if err != nil {
		return nil, classify(err)
	}
	res := &ScanResult{Kind: kind}
	techs := map[string]map[string]bool{}
	var order []string
	for _, h := range extract(kind, data) {
		k := string(h.Token)
		if techs[k] == nil {
			techs[k] = map[string]bool{}
			order = append(order, k)
		}
		techs[k][h.Technique] = true
	}
	for _, k := range order {
		info, err := key.Open([]byte(k))
		if err != nil {
			res.Foreign++
			continue
		}
		m := Match{ID: info.ID, Recipient: info.Recipient, Time: info.Time}
		for t := range techs[k] {
			m.Techniques = append(m.Techniques, t)
		}
		sort.Strings(m.Techniques)
		res.Matches = append(res.Matches, m)
	}
	sort.SliceStable(res.Matches, func(i, j int) bool { return res.Matches[i].Time.After(res.Matches[j].Time) })
	return res, nil
}

// Copy is one fingerprinted copy of a distributed file.
type Copy struct {
	Recipient  string
	ID         string
	Time       time.Time
	Filename   string
	Data       []byte
	Techniques []string
	Warnings   []string
}

// ParseRecipients validates, trims and de-duplicates recipient labels.
func ParseRecipients(in []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, r := range in {
		r, err := token.ValidateRecipient(r)
		if err != nil {
			return nil, classify(err)
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, fail(CodeNoRecipients, "no recipients given")
	}
	return out, nil
}

// Distribute produces one uniquely fingerprinted copy of data per recipient.
// It is all-or-nothing, and every copy is verified by extracting the
// fingerprint back out before it is returned.
func Distribute(key *token.Key, name string, data []byte, recipients []string, now time.Time) ([]Copy, error) {
	recipients, err := ParseRecipients(recipients)
	if err != nil {
		return nil, err
	}
	kind, err := Detect(name, data)
	if err != nil {
		return nil, classify(err)
	}
	if pre, err := Scan(key, name, data); err == nil && len(pre.Matches) > 0 {
		return nil, fail(CodeAlreadyMarked,
			"this file already carries a fingerprint (issued to %q); distribute the original file instead", pre.Matches[0].Recipient)
	}

	base := baseName(name)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	used := map[string]bool{}
	copies := make([]Copy, 0, len(recipients))

	for _, rcp := range recipients {
		tok, info, err := key.Seal(rcp, now)
		if err != nil {
			return nil, classify(err)
		}
		var out []byte
		var techs, warns []string
		switch kind {
		case PDF:
			r, err := pdf.Embed(data, tok)
			if err != nil {
				return nil, classify(err)
			}
			out, techs, warns = r.Data, r.Techniques, r.Warnings
		case PNG:
			r, err := png.Embed(data, tok)
			if err != nil {
				return nil, classify(err)
			}
			out, techs, warns = r.Data, r.Techniques, r.Warnings
		case TXT:
			o, n, err := txt.Embed(data, tok)
			if err != nil {
				return nil, classify(err)
			}
			out, techs = o, []string{txt.Technique}
			if n == 1 {
				warns = append(warns, "only one copy of the fingerprint fits (the file has a single line)")
			}
		}
		if err := verify(key, kind, out, tok, techs); err != nil {
			return nil, err
		}
		fname := uniqueName(stem, ext, rcp, used)
		copies = append(copies, Copy{
			Recipient: rcp, ID: info.ID, Time: info.Time, Filename: fname,
			Data: out, Techniques: techs, Warnings: warns,
		})
	}
	return copies, nil
}

// verify proves that out yields tok through every technique that was written.
func verify(key *token.Key, kind Kind, out, tok []byte, techs []string) error {
	found := map[string]bool{}
	for _, h := range extract(kind, out) {
		if bytes.Equal(h.Token, tok) {
			found[h.Technique] = true
		}
	}
	for _, t := range techs {
		if !found[t] {
			return fail(CodeInternal, "self-check failed: layer %s could not be read back; no file was produced", t)
		}
	}
	if _, err := key.Open(tok); err != nil {
		return fail(CodeInternal, "self-check failed: token does not authenticate")
	}
	return nil
}

func uniqueName(stem, ext, recipient string, used map[string]bool) string {
	var b strings.Builder
	for _, r := range recipient {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '.', r == '-', r == '_':
			b.WriteRune(r)
		case r == '@':
			b.WriteString("_at_")
		default:
			b.WriteByte('_')
		}
	}
	slug := strings.Trim(b.String(), "._-")
	if r := []rune(slug); len(r) > 40 {
		slug = strings.Trim(string(r[:40]), "._-")
	}
	if slug == "" {
		slug = "recipient"
	}
	stem = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, strings.Trim(stem, " "))
	if stem == "" {
		stem = "file"
	}
	name := stem + "__" + slug + ext
	for n := 2; used[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s__%s_%d%s", stem, slug, n, ext)
	}
	used[strings.ToLower(name)] = true
	return name
}
