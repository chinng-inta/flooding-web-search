package protocol

import (
	"encoding/json"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"strings"
	"testing"
)

func TestResultMetadataLimitsPreserveLargeValidRecord(t *testing.T) {
	id, _ := identity.Generate()
	r := record.Record{URL: "https://e.test/" + strings.Repeat("u", config.MaxURLBytes-len("https://e.test/")), Title: strings.Repeat("t", config.MaxTitleBytes), Description: strings.Repeat("x", config.MaxDescriptionBytes), Lang: "en"}
	r, e := r.Normalize(id.PeerID())
	if e != nil {
		t.Fatal(e)
	}
	good := Hit{URL: r.URL, CanonicalURL: r.CanonicalURL, Title: r.Title, Description: r.Description, Lang: r.Lang, Rank: 1}
	m := Message{Type: "result", From: id.PeerID(), Hits: []Hit{good}}
	b, _ := json.Marshal(m)
	if len(b) <= 72<<10 {
		t.Fatal("test must exceed proposed 72KiB limit")
	}
	if e = m.ValidateResult(config.Defaults().Limits); e != nil {
		t.Fatal("valid large record refused", e)
	}
	cases := []struct {
		name   string
		change func(*Hit)
	}{
		{"description", func(h *Hit) { h.Description += "x" }},
		{"title", func(h *Hit) { h.Title += "x" }},
		{"url", func(h *Hit) { h.URL += "x" }},
		{"canonical", func(h *Hit) {
			h.CanonicalURL = "https://e.test/" + strings.Repeat("x", config.MaxCanonicalURLBytes)
		}},
		{"lang", func(h *Hit) { h.Lang = strings.Repeat("a", config.MaxLanguageBytes+1) }},
		{"category", func(h *Hit) { h.Categories = []string{"/" + strings.Repeat("x", config.MaxFilterBytes)} }},
		{"category_count", func(h *Hit) {
			for i := 0; i < config.MaxFilterItems+1; i++ {
				h.Categories = append(h.Categories, "/a")
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := good
			tc.change(&h)
			m.Hits = []Hit{h}
			if e := m.ValidateResult(config.Defaults().Limits); e == nil {
				t.Fatal("oversized metadata accepted")
			}
		})
	}
}
