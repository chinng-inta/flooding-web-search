package bleve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	b "github.com/blevesearch/bleve/v2"
	_ "github.com/blevesearch/bleve/v2/analysis/analyzer/custom"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	indexapi "github.com/blevesearch/bleve_index_api"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/merge"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

type Store struct {
	db   b.Index
	peer string
	ja   *japanese
	// 始めた書き込みと終えた書き込みの数。検索と重なったかを調べる。
	started, finished atomic.Uint64
}

const schemaVersion = "fws-index/3-urlnorm/3-kagome/2"

func Mapping() (*mapping.IndexMappingImpl, error) {
	m := b.NewIndexMapping()
	m.ScoringModel = indexapi.BM25Scoring
	m.TypeField = "_type"
	m.StoreDynamic = false
	m.IndexDynamic = false
	m.DocValuesDynamic = false
	if e := m.AddCustomAnalyzer("ja", map[string]interface{}{"type": "custom", "tokenizer": "fws_kagome"}); e != nil {
		return nil, e
	}
	makeDoc := func(analyzer string) *mapping.DocumentMapping {
		d := b.NewDocumentStaticMapping()
		for _, name := range []string{"title", "description"} {
			f := b.NewTextFieldMapping()
			f.Analyzer = analyzer
			f.Store = true
			f.IncludeTermVectors = false
			f.IncludeInAll = false
			f.DocValues = false
			d.AddFieldMappingsAt(name, f)
		}
		for _, name := range []string{"url", "canonical_url", "lang", "analyzer", "content_type", "peer_id"} {
			f := b.NewKeywordFieldMapping()
			f.Store = name == "url"
			f.IncludeTermVectors = false
			f.IncludeInAll = false
			if name == "url" {
				f.Index = false
			}
			if name == "url" || name == "canonical_url" || name == "peer_id" {
				f.DocValues = false
			}
			d.AddFieldMappingsAt(name, f)
		}
		cats := b.NewDocumentStaticMapping()
		f := b.NewKeywordFieldMapping()
		f.Store = false
		f.IncludeTermVectors = false
		f.IncludeInAll = false
		cats.AddFieldMappingsAt("path", f)
		d.AddSubDocumentMapping("categories", cats)
		dt := b.NewDateTimeFieldMapping()
		dt.Store = false
		dt.IncludeInAll = false
		d.AddFieldMappingsAt("fetched_at", dt)
		d.AddSubDocumentMapping("_all", b.NewDocumentDisabledMapping())
		return d
	}
	m.DefaultMapping = makeDoc("standard")
	m.AddDocumentMapping("ja", makeDoc("ja"))
	return m, nil
}
func Open(path, peer string) (*Store, error) {
	var db b.Index
	var e error
	created := false
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return nil, e
		}
		var m *mapping.IndexMappingImpl
		m, e = Mapping()
		if e != nil {
			return nil, e
		}
		db, e = b.NewUsing(path, m, b.Config.DefaultIndexType, b.Config.DefaultKVStore, map[string]interface{}{"bolt_timeout": config.IndexLockTimeout.String()})
		created = e == nil
	} else if err != nil {
		return nil, err
	} else {
		db, e = b.OpenUsing(path, map[string]interface{}{"bolt_timeout": config.IndexLockTimeout.String()})
	}
	if e != nil {
		return nil, e
	}
	if created {
		batch := db.NewBatch()
		batch.SetInternal([]byte("schema_version"), []byte(schemaVersion))
		batch.SetInternal(seedKey, seedPending)
		e = db.Batch(batch)
	} else {
		var version []byte
		version, e = db.GetInternal([]byte("schema_version"))
		if e == nil && !bytes.Equal(version, []byte(schemaVersion)) {
			e = fmt.Errorf("索引 %q の形式が非対応です（空の検出版は無印/未初期化索引）（検出版 %q、必要版 %q）。既存索引を保持し、元JSONLから別のindex_pathへ再投入してください", path, version, schemaVersion)
		}
	}
	if e != nil {
		_ = db.Close()
		return nil, e
	}
	ja, e := newJapanese()
	if e != nil {
		_ = db.Close()
		return nil, e
	}
	return &Store{db: db, peer: peer, ja: ja}, nil
}

// filterValuesは書き方をそろえ、空の指定と重複を除く。残らなければ、絞り込みの指定なしとして扱う。
// 古い3.0のピアが送る検索を拒否しないよう、受信時の検査ではなくここで直す。
func filterValues(values []string, normalize func(string) string) []string {
	var out []string
	for _, v := range values {
		if v = normalize(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// categoryPathは「Computers/」などを「/Computers」にそろえる。根だけの指定は空を返す。
func categoryPath(s string) string {
	if s = strings.Trim(strings.TrimSpace(s), "/"); s == "" {
		return ""
	}
	return "/" + s
}

type metadata struct {
	Lang       string
	Categories []string
}

func (s *Store) Upsert(ctx context.Context, recs []record.Record) error {
	batch, e := s.batch(ctx, recs)
	if e != nil {
		return e
	}
	return s.apply(batch)
}

// 初期データを投入したかどうかの印。印のない索引は、この仕組みより前に作られたもの。
var (
	seedKey     = []byte("seed")
	seedPending = []byte("pending")
	seedDone    = []byte("done")
)

// Seedは初期データを、索引を作ってから1回だけ投入する。投入したかどうかを返す。
// 毎回投入すると、削除した文書が再起動で戻る。印のない索引は投入済みとみなす。
func (s *Store) Seed(ctx context.Context, recs []record.Record) (bool, error) {
	state, e := s.db.GetInternal(seedKey)
	if e != nil || !bytes.Equal(state, seedPending) {
		return false, e
	}
	batch, e := s.batch(ctx, recs)
	if e != nil {
		return false, e
	}
	batch.SetInternal(seedKey, seedDone)
	return true, s.apply(batch)
}
func (s *Store) apply(batch *b.Batch) error {
	s.started.Add(1)
	defer s.finished.Add(1)
	return s.db.Batch(batch)
}
func (s *Store) batch(ctx context.Context, recs []record.Record) (*b.Batch, error) {
	batch := s.db.NewBatch()
	for _, r := range recs {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		var e error
		r, e = r.Normalize(s.peer)
		if e != nil {
			return nil, fmt.Errorf("URL %q: %w", r.URL, e)
		}
		key := r.CanonicalURL
		var doc map[string]interface{}
		raw, e := json.Marshal(r)
		if e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &doc); e != nil {
			return nil, e
		}
		if strings.Split(r.Lang, "-")[0] == "ja" {
			doc["_type"] = "ja"
		} else {
			doc["_type"] = "standard"
		}
		doc["analyzer"] = doc["_type"]
		if e = batch.Index(key, doc); e != nil {
			return nil, e
		}
		meta := metadata{Lang: r.Lang}
		for _, c := range r.Categories {
			meta.Categories = append(meta.Categories, c.Path)
		}
		raw, e = json.Marshal(meta)
		if e != nil {
			return nil, e
		}
		batch.SetInternal([]byte("meta:"+key), raw)
	}
	return batch, nil
}
func (s *Store) Delete(ctx context.Context, urls []string) error {
	batch := s.db.NewBatch()
	for _, u := range urls {
		if e := ctx.Err(); e != nil {
			return e
		}
		key, e := merge.Normalize(u)
		if e != nil {
			return e
		}
		batch.Delete(key)
		batch.DeleteInternal([]byte("meta:" + key))
	}
	return s.apply(batch)
}

// readは、検索結果と、それと同じ時点の言語・分類を返す。
// 言語と分類は索引の別の場所にあり、検索とは別に読み出す。その間に書き込みが反映されると新旧が混ざる。
// 書き込みと重なったときは、検索の前と後に読んだ値が同じになるまで検索し直す。
// 1回の書き込みが反映されるのは一瞬なので、大きな投入の間も、検索し直しは続かない。
func (s *Store) read(ctx context.Context, req *b.SearchRequest) (*b.SearchResult, map[string][]byte, error) {
	started := s.started.Load()
	quiet := s.finished.Load() == started
	var before map[string][]byte
	for {
		res, e := s.db.SearchInContext(ctx, req)
		if e != nil {
			return nil, nil, e
		}
		after := make(map[string][]byte, len(res.Hits))
		for _, h := range res.Hits {
			if after[h.ID], e = s.db.GetInternal([]byte("meta:" + h.ID)); e != nil {
				return nil, nil, e
			}
		}
		if quiet && s.started.Load() == started {
			return res, after, nil
		}
		same := before != nil
		for id, meta := range after {
			old, ok := before[id]
			same = same && ok && bytes.Equal(old, meta)
		}
		if same {
			return res, after, nil
		}
		before = after
	}
}

// 1回の検索で前方一致にする語の数の上限。候補の数だけ手間がかかるため。
const maxPrefixes = 5

// japaneseQueryは、すべての語を含む文書を探す。辞書にないカタカナの語は、次のどれかで当たりとする。
// 語そのもの、分けた語のすべて、語で始まるカタカナの語（「サイバー」で「サイバーセキュリティ」）。
// 辞書にある語は前方一致にしない。「インド」で「インドネシア」が当たるのを防ぐ。
func japaneseQuery(words []word, field string) query.Query {
	term := func(s string) query.Query {
		t := b.NewTermQuery(s)
		t.SetField(field)
		return t
	}
	var all []query.Query
	prefixes := 0
	for _, w := range words {
		any := []query.Query{term(w.term)}
		if len(w.parts) > 0 && !slices.ContainsFunc(w.parts, func(p part) bool { return utf8.RuneCountInString(p.term) < 2 }) {
			var parts []query.Query
			for _, p := range w.parts {
				parts = append(parts, term(p.term))
			}
			any = append(any, b.NewConjunctionQuery(parts...))
		}
		if w.unknown && katakana(w.term) && utf8.RuneCountInString(w.term) >= 3 && prefixes < maxPrefixes {
			prefixes++
			p := b.NewPrefixQuery(w.term)
			p.SetField(field)
			any = append(any, p)
		}
		if len(any) == 1 {
			all = append(all, any[0])
		} else {
			all = append(all, b.NewDisjunctionQuery(any...))
		}
	}
	if len(all) == 0 {
		return b.NewMatchNoneQuery()
	}
	return b.NewConjunctionQuery(all...)
}
func (s *Store) Search(ctx context.Context, q index.Query) ([]index.Hit, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	var branches []query.Query
	words := s.ja.words(q.Text)
	for _, a := range []string{"standard", "ja"} {
		var text []query.Query
		for _, field := range []string{"title", "description"} {
			if a == "ja" {
				text = append(text, japaneseQuery(words, field))
				continue
			}
			m := b.NewMatchQuery(q.Text)
			m.SetField(field)
			m.Analyzer = a
			m.SetOperator(query.MatchQueryOperatorAnd)
			text = append(text, m)
		}
		t := b.NewTermQuery("ja")
		t.SetField("analyzer")
		t.SetBoost(0)
		if a == "ja" {
			branches = append(branches, b.NewConjunctionQuery(b.NewDisjunctionQuery(text...), t))
		} else {
			branch := b.NewBooleanQuery()
			branch.AddMust(b.NewDisjunctionQuery(text...))
			branch.AddMustNot(t)
			branches = append(branches, branch)
		}
	}
	clauses := []query.Query{b.NewDisjunctionQuery(branches...)}
	if langs := filterValues(q.Filters.Lang, func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }); len(langs) > 0 {
		var opts []query.Query
		for _, lang := range langs {
			t := b.NewTermQuery(lang)
			t.SetField("lang")
			t.SetBoost(0)
			p := b.NewPrefixQuery(lang + "-")
			p.SetField("lang")
			p.SetBoost(0)
			opts = append(opts, t, p)
		}
		clauses = append(clauses, b.NewDisjunctionQuery(opts...))
	}
	if cats := filterValues(q.Filters.Categories, categoryPath); len(cats) > 0 {
		var opts []query.Query
		for _, cat := range cats {
			t := b.NewTermQuery(cat)
			t.SetField("categories.path")
			t.SetBoost(0)
			p := b.NewPrefixQuery(cat + "/")
			p.SetField("categories.path")
			p.SetBoost(0)
			opts = append(opts, t, p)
		}
		clauses = append(clauses, b.NewDisjunctionQuery(opts...))
	}
	req := b.NewSearchRequestOptions(b.NewConjunctionQuery(clauses...), q.TopK, 0, false)
	req.Fields = []string{"url", "title", "description"}
	res, metas, e := s.read(ctx, req)
	if e != nil {
		return nil, e
	}
	out := make([]index.Hit, 0, len(res.Hits))
	for _, h := range res.Hits {
		metaBytes := metas[h.ID]
		if metaBytes == nil {
			// 検索の後、読み出す前に削除された。稼働中の削除で検索全体を失敗にしない。
			continue
		}
		var meta metadata
		if e = json.Unmarshal(metaBytes, &meta); e != nil {
			return nil, fmt.Errorf("索引メタデータ: %w", e)
		}
		str := func(k string) string { v, _ := h.Fields[k].(string); return v }
		out = append(out, index.Hit{URL: str("url"), CanonicalURL: h.ID, Title: str("title"), Description: str("description"), Score: h.Score, Rank: len(out) + 1, Lang: meta.Lang, Categories: meta.Categories})
	}
	return out, nil
}
func (s *Store) Stats(ctx context.Context) (index.Stats, error) {
	if e := ctx.Err(); e != nil {
		return index.Stats{}, e
	}
	n, e := s.db.DocCount()
	return index.Stats{Documents: n}, e
}
func (s *Store) Close() error { return s.db.Close() }
