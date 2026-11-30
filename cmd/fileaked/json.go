package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/wsszdev/fileaked/internal/core"
)

type jsonMatch struct {
	ID         string   `json:"id"`
	Recipient  string   `json:"recipient"`
	IssuedAt   string   `json:"issued_at"`
	Techniques []string `json:"techniques"`
}

func printJSON(w io.Writer, file string, res *core.ScanResult) {
	out := struct {
		File    string      `json:"file"`
		Kind    core.Kind   `json:"kind"`
		Found   bool        `json:"found"`
		Matches []jsonMatch `json:"matches"`
		Foreign int         `json:"unreadable_markers"`
	}{File: file, Kind: res.Kind, Found: len(res.Matches) > 0, Matches: []jsonMatch{}, Foreign: res.Foreign}
	for _, m := range res.Matches {
		out.Matches = append(out.Matches, jsonMatch{m.ID, m.Recipient, m.Time.Format(time.RFC3339), m.Techniques})
	}
	_ = json.NewEncoder(w).Encode(out)
}
