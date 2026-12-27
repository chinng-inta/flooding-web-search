package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

// uncountedは、変更した後の件数を返せない索引。
type uncounted struct {
	index.Index
	changed bool
}

func (x *uncounted) Upsert(ctx context.Context, r []record.Record) error {
	x.changed = true
	return x.Index.Upsert(ctx, r)
}
func (x *uncounted) Delete(ctx context.Context, u []string) error {
	x.changed = true
	return x.Index.Delete(ctx, u)
}
func (x *uncounted) Stats(ctx context.Context) (index.Stats, error) {
	if x.changed {
		return index.Stats{}, errors.New("件数なし")
	}
	return x.Index.Stats(ctx)
}

func TestAppliedChangeSucceedsWithoutCounts(t *testing.T) {
	n := adminNode(t)
	x := &uncounted{Index: n.Index}
	n.Index = x
	h := Handler(n, Options{Token: "right"})
	w := call(h, "POST", "/v1/admin/records", "right", live)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"records":2`) || strings.Contains(w.Body.String(), "documents") {
		t.Fatal(w.Code, w.Body)
	}
	x.changed = false
	w = call(h, "POST", "/v1/admin/records/delete", "right", `{"urls":["https://live.test/a"]}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"records":1`) || strings.Contains(w.Body.String(), "removed") {
		t.Fatal(w.Code, w.Body)
	}
}
