package record

import (
	"strings"
	"testing"
)

func TestBrokenJSONLDoesNotPartiallyIngest(t *testing.T) {
	input := "{\"url\":\"https://example.test/\",\"title\":\"test\"}\n{broken}\n"
	r, e := ReadJSONL(strings.NewReader(input))
	if e == nil || r != nil {
		t.Fatal("破損行を飛ばして部分投入した")
	}
	if e = (Record{URL: "file:///etc/passwd", Title: "x"}).Validate(); e == nil {
		t.Fatal("HTTP以外のURLを受理")
	}
}

func TestEnumBOMURLAndLineErrors(t *testing.T) {
	if e := (Record{URL: "https://e.test/", Title: "x", ContentType: "article|docs"}).Validate(); e == nil {
		t.Fatal("enum substring accepted")
	}
	if e := (Record{URL: "https://e.test/", Title: "x", Lang: "../ja"}).Validate(); e == nil {
		t.Fatal("invalid lang accepted")
	}
	r, e := ReadJSONL(strings.NewReader("\ufeff{\"url\":\"https://e.test/?a=1;b=2\",\"title\":\"x\"}\n"))
	if e != nil || len(r) != 1 {
		t.Fatalf("BOM/semicolon: %+v %v", r, e)
	}
	_, e = ReadJSONL(strings.NewReader("\n{\"url\":\"https://e.test/?q=100%\",\"title\":\"x\"}\n"))
	if e == nil || !strings.Contains(e.Error(), "2行") || !strings.Contains(e.Error(), "https://e.test/?q=100%") {
		t.Fatalf("missing location: %v", e)
	}
	_, e = ReadJSONL(strings.NewReader(strings.Repeat("x", (1<<20)+1)))
	if e == nil || !strings.Contains(e.Error(), "1行") {
		t.Fatal(e)
	}
}
