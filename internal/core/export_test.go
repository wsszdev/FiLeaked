package core

import "github.com/wsszdev/fileaked/internal/pdf"

// embedForTest stamps a PDF directly, bypassing Distribute's double-stamp guard.
func embedForTest(data, tok []byte) ([]byte, []string, []string, error) {
	r, err := pdf.Embed(data, tok)
	if err != nil {
		return nil, nil, nil, err
	}
	return r.Data, r.Techniques, r.Warnings, nil
}
