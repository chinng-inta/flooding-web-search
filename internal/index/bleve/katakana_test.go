package bleve

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

func TestKatakanaCompounds(t *testing.T) {
	ctx := context.Background()
	s, e := Open(filepath.Join(t.TempDir(), "index"), "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	var recs []record.Record
	for name, title := range map[string]string{
		"samurai":   "野球日本代表 侍ジャパンオフィシャルサイト",
		"cyber":     "サイバーセキュリティの基本",
		"site":      "ジャパン社のオフィシャルな案内サイト",
		"indonesia": "インドネシアの首都",
		"sake":      "ジャパニーズウイスキー",
	} {
		recs = append(recs, record.Record{URL: "https://e.test/" + name, Title: title, Lang: "ja"})
	}
	if e = s.Upsert(ctx, recs); e != nil {
		t.Fatal(e)
	}
	for q, want := range map[string][]string{
		"侍ジャパン": {"samurai"},
		"侍ジャパンオフィシャルサイト": {"samurai"},
		"オフィシャル 代表":      {"samurai"},
		"ジャパンオフィシャルサイト":  {"samurai", "site"},
		"サイバー":       {"cyber"},
		"サイバーセキュリティ": {"cyber"},
		"セキュリティ":     {"cyber"},
		"インド":        nil,
		"侍 サイバー":     nil,
		"。、":         nil,
		"ジャパンオフィシャルサイト 侍": {"samurai"},
	} {
		hits, e := s.Search(ctx, index.Query{Text: q, TopK: 20})
		if e != nil {
			t.Fatal(q, e)
		}
		var got []string
		for _, h := range hits {
			got = append(got, h.URL[len("https://e.test/"):])
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, 期待 %v", q, got, want)
		}
	}
}

// 元の語は必ず残す。残さないと、前の版で作った索引や、前の版での検索と合わなくなる。
func TestTokenizeKeepsOriginalWords(t *testing.T) {
	j, e := newJapanese()
	if e != nil {
		t.Fatal(e)
	}
	var got []string
	for _, k := range j.Tokenize([]byte("侍ジャパンオフィシャルサイト")) {
		got = append(got, string(k.Term))
		if string([]byte("侍ジャパンオフィシャルサイト")[k.Start:k.End]) != string(k.Term) {
			t.Error("位置", string(k.Term), k.Start, k.End)
		}
	}
	if !slices.Equal(got, []string{"侍", "ジャパンオフィシャルサイト", "ジャパン", "オフィシャル", "サイト"}) {
		t.Error(got)
	}
}
