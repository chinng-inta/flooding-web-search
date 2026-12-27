package index

import (
	"context"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

type Filters struct {
	Lang       []string `json:"lang,omitempty"`
	Categories []string `json:"categories,omitempty"`
}
type Query struct {
	Text    string
	TopK    int
	Filters Filters
}
type Hit struct {
	URL          string   `json:"url"`
	CanonicalURL string   `json:"canonical_url,omitempty"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Score        float64  `json:"score"`
	Rank         int      `json:"rank"`
	Lang         string   `json:"lang,omitempty"`
	Categories   []string `json:"categories,omitempty"`
}
type Stats struct {
	Documents uint64 `json:"documents"`
}
type Index interface {
	Upsert(context.Context, []record.Record) error
	Delete(context.Context, []string) error
	Search(context.Context, Query) ([]Hit, error)
	Stats(context.Context) (Stats, error)
	Close() error
}
