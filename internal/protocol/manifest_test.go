package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
)

type vector struct {
	Seed        string   `json:"seed_hex"`
	From        string   `json:"from"`
	Query       Message  `json:"query"`
	Hits        []Hit    `json:"hits"`
	QueryHash   string   `json:"query_hash_hex"`
	PayloadHash string   `json:"payload_sha256_hex"`
	Manifest    Manifest `json:"manifest"`
}

func loadVector(t testing.TB) (vector, *identity.Identity) {
	t.Helper()
	raw, e := os.ReadFile("testdata/manifest-v1.json")
	if e != nil {
		t.Fatal(e)
	}
	var v vector
	if e = json.Unmarshal(raw, &v); e != nil {
		t.Fatal(e)
	}
	seed, e := hex.DecodeString(v.Seed)
	if e != nil {
		t.Fatal(e)
	}
	return v, &identity.Identity{Key: ed25519.NewKeyFromSeed(seed)}
}

// 固定データはscripts/manifest_vector.pyが独立に計算した値。食い違えば通信仕様が変わっている。
func TestManifestMatchesFixedVector(t *testing.T) {
	v, id := loadVector(t)
	if id.PeerID() != v.From {
		t.Fatal(id.PeerID())
	}
	if h := queryHash(v.Query); hex.EncodeToString(h[:]) != v.QueryHash {
		t.Fatalf("検索条件のハッシュ: %x", h)
	}
	m, e := SignHits(id, v.Query, v.Hits)
	if e != nil || !reflect.DeepEqual(*m, v.Manifest) {
		t.Fatalf("目録: %+v %v", m, e)
	}
	verified, e := v.Manifest.Verify(v.Query, v.From)
	if e != nil {
		t.Fatal(e)
	}
	if h := sha256.Sum256(manifestPayload(v.Query, id.Key.Public().(ed25519.PublicKey), verified.hashes)); hex.EncodeToString(h[:]) != v.PayloadHash {
		t.Fatalf("署名対象: %x", h)
	}
	if e = verified.Match(v.Hits); e != nil {
		t.Fatal(e)
	}
}

// 結果の項目を足したときに、ハッシュへの追加を忘れると失敗する。
func TestEveryHitFieldIsSigned(t *testing.T) {
	v, _ := loadVector(t)
	verified, e := v.Manifest.Verify(v.Query, v.From)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < reflect.TypeOf(Hit{}).NumField(); i++ {
		h := v.Hits[0]
		h.Categories = append([]string{}, h.Categories...)
		switch f := reflect.ValueOf(&h).Elem().Field(i); f.Kind() {
		case reflect.String:
			f.SetString(f.String() + "x")
		case reflect.Int:
			f.SetInt(2)
		case reflect.Slice:
			f.Index(0).SetString("/Changed")
		default:
			t.Fatalf("未対応の型: %s", f.Kind())
		}
		if verified.Match([]Hit{h}) == nil {
			t.Errorf("%sの書き換えを受理", reflect.TypeOf(Hit{}).Field(i).Name)
		}
	}
	// 項目の境界をずらしても同じハッシュにならない。
	a, b := Hit{Title: "ab", Description: "c"}, Hit{Title: "a", Description: "bc"}
	if a.hash() == b.hash() {
		t.Fatal("項目の境界が区別されない")
	}
}

func TestManifestIsBoundToSearchAndSource(t *testing.T) {
	v, _ := loadVector(t)
	other, _ := identity.Generate()
	cases := map[string]func(*Message, *Manifest, *string){
		"query_id":   func(q *Message, _ *Manifest, _ *string) { q.QueryID = "01K6PMAAAA0000000000000001" },
		"q":          func(q *Message, _ *Manifest, _ *string) { q.Q += "x" },
		"top_k":      func(q *Message, _ *Manifest, _ *string) { q.TopK++ },
		"lang":       func(q *Message, _ *Manifest, _ *string) { q.Filters.Lang = nil },
		"categories": func(q *Message, _ *Manifest, _ *string) { q.Filters.Categories = []string{"/Other"} },
		"from":       func(_ *Message, _ *Manifest, from *string) { *from = other.PeerID() },
		"hash順":      func(_ *Message, m *Manifest, _ *string) { m.Hashes = []string{m.Hashes[1], m.Hashes[0]} },
		"hash欠落":     func(_ *Message, m *Manifest, _ *string) { m.Hashes = m.Hashes[:1] },
		"hash書式":     func(_ *Message, m *Manifest, _ *string) { m.Hashes = []string{m.Hashes[0] + "\n", m.Hashes[1]} },
		"署名なし":       func(_ *Message, m *Manifest, _ *string) { m.Sig = "" },
		"空の目録":       func(_ *Message, m *Manifest, _ *string) { m.Hashes = nil },
		"件数超過":       func(q *Message, _ *Manifest, _ *string) { q.TopK = 1 },
	}
	for name, change := range cases {
		q, m, from := v.Query, v.Manifest, v.From
		change(&q, &m, &from)
		if _, e := m.Verify(q, from); e == nil {
			t.Errorf("%sの変更を受理", name)
		}
	}
	if _, e := (*Manifest)(nil).Verify(v.Query, v.From); e == nil {
		t.Error("目録のない結果を受理")
	}
	// 中継で変わる項目は署名に影響しない。
	q := v.Query
	q.HopsRemaining, q.Deadline = 1, time.Now()
	if _, e := v.Manifest.Verify(q, v.From); e != nil {
		t.Fatal(e)
	}
}

func TestSigningRejectsTextThatJSONWouldChange(t *testing.T) {
	v, id := loadVector(t)
	broken := "\xff"
	for name, h := range map[string]Hit{
		"url": {URL: broken, Rank: 1}, "title": {Title: broken, Rank: 1}, "description": {Description: broken, Rank: 1},
		"lang": {Lang: broken, Rank: 1}, "categories": {Categories: []string{broken}, Rank: 1}, "canonical_url": {CanonicalURL: broken, Rank: 1},
	} {
		if _, e := SignHits(id, v.Query, []Hit{h}); e == nil {
			t.Errorf("%sの不正なUTF-8に署名した", name)
		}
	}
	if _, e := SignHits(id, v.Query, []Hit{{Rank: 2}}); e == nil {
		t.Error("連番でない順位に署名した")
	}
	q := Message{Type: "query", QueryID: v.Query.QueryID, Q: "x", TopK: 1, Deadline: time.Now()}
	if e := q.ValidateQuery(); e != nil {
		t.Fatal(e)
	}
	q.Q = broken
	if q.ValidateQuery() == nil {
		t.Error("不正なUTF-8の検索語を受理")
	}
	q.Q, q.Filters.Lang = "x", []string{broken}
	if q.ValidateQuery() == nil {
		t.Error("不正なUTF-8のフィルタを受理")
	}
}

func TestWireHitHasNoScore(t *testing.T) {
	raw, e := json.Marshal(Message{Type: "result", Hits: []Hit{{URL: "https://e.test/", Rank: 1}}})
	if e != nil || strings.Contains(string(raw), "score") {
		t.Fatalf("%s %v", raw, e)
	}
}

func TestFeatures(t *testing.T) {
	if got := CommonFeatures([]string{"b", "a", "b", "mine"}, []string{"a", "b", "unknown"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
	if !ValidFeatures(nil) || !ValidFeatures([]string{"category-summary.v1"}) || !ValidFeatures(Features) {
		t.Fatal("正しい一覧を拒否")
	}
	for _, bad := range [][]string{{""}, {"A"}, {"a b"}, {strings.Repeat("a", config.MaxFeatureBytes+1)}, make([]string, config.MaxFeatures+1)} {
		if ValidFeatures(bad) {
			t.Errorf("不正な一覧を受理: %q", bad)
		}
	}
}

func benchmarkHits(b *testing.B) (Message, *identity.Identity, []Hit) {
	v, id := loadVector(b)
	hits := make([]Hit, v.Query.TopK)
	for i := range hits {
		hits[i] = Hit{URL: "https://example.com/post", Title: strings.Repeat("題", 40), Description: strings.Repeat("説明", 100), Rank: i + 1}
	}
	return v.Query, id, hits
}

func BenchmarkSign20Hits(b *testing.B) {
	q, id, hits := benchmarkHits(b)
	for b.Loop() {
		if _, e := SignHits(id, q, hits); e != nil {
			b.Fatal(e)
		}
	}
}

func BenchmarkVerify20Hits(b *testing.B) {
	q, id, hits := benchmarkHits(b)
	m, _ := SignHits(id, q, hits)
	for b.Loop() {
		v, e := m.Verify(q, id.PeerID())
		if e == nil {
			e = v.Match(hits)
		}
		if e != nil {
			b.Fatal(e)
		}
	}
}
