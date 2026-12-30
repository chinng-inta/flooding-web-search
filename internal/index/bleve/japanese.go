package bleve

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/blevesearch/bleve/v2/analysis"
	"github.com/blevesearch/bleve/v2/registry"
	"github.com/chinng-inta/flooding-web-search/internal/dictionary"
	"github.com/ikawaha/kagome/v2/tokenizer"
)

// Bleve v2.5.3 には analysis/lang/ja がないためKagomeを登録する。
type japanese struct {
	mu sync.Mutex
	t  *tokenizer.Tokenizer
}

// wordは文章から切り出した語。partsは、辞書にない語（「ジャパンオフィシャルサイト」など）を分けたもの。
type word struct {
	term       string
	start, end int
	unknown    bool
	parts      []part
}
type part struct {
	term       string
	start, end int
}

func newJapanese() (*japanese, error) {
	d, e := dictionary.Current()
	if e != nil {
		return nil, e
	}
	t, e := tokenizer.New(d, tokenizer.OmitBosEos())
	if e != nil {
		return nil, e
	}
	return &japanese{t: t}, nil
}

func (j *japanese) words(text string) []word {
	j.mu.Lock()
	defer j.mu.Unlock()
	offset := 0
	var out []word
	for _, t := range j.t.Tokenize(text) {
		if t.Class == tokenizer.DUMMY {
			continue
		}
		if strings.TrimSpace(t.Surface) == "" {
			continue
		}
		pos := t.POS()
		if len(pos) > 1 && pos[0] == "記号" && pos[1] != "アルファベット" {
			continue
		}
		at := strings.Index(text[offset:], t.Surface)
		if at < 0 {
			continue
		}
		w := word{term: strings.ToLower(t.Surface), start: offset + at, unknown: t.Class == tokenizer.UNKNOWN}
		w.end = w.start + len(t.Surface)
		offset = w.end
		if w.unknown && katakana(t.Surface) {
			w.parts = j.split(t.Surface, w.start)
		}
		out = append(out, w)
	}
	return out
}

// splitは、続いたカタカナを辞書にある語で分ける。分けられなければ空を返す。
func (j *japanese) split(s string, start int) []part {
	tokens := j.t.Analyze(s, tokenizer.Search)
	if len(tokens) < 2 {
		return nil
	}
	out := make([]part, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, part{term: strings.ToLower(t.Surface), start: start, end: start + len(t.Surface)})
		start += len(t.Surface)
	}
	return out
}

func katakana(s string) bool {
	for _, r := range s {
		if !unicode.Is(unicode.Katakana, r) && r != 'ー' && r != '・' {
			return false
		}
	}
	return s != ""
}

// Tokenizeは索引に入れる語を返す。分けた語は、元の語に加えて同じ位置に入れる。
// 元の語を必ず残すので、分ける前の版で作った索引とも混在できる。
func (j *japanese) Tokenize(input []byte) analysis.TokenStream {
	var out analysis.TokenStream
	for i, w := range j.words(string(input)) {
		out = append(out, &analysis.Token{Term: []byte(w.term), Start: w.start, End: w.end, Position: i + 1, Type: analysis.Ideographic})
		for _, p := range w.parts {
			if utf8.RuneCountInString(p.term) > 1 {
				out = append(out, &analysis.Token{Term: []byte(p.term), Start: p.start, End: p.end, Position: i + 1, Type: analysis.Ideographic})
			}
		}
	}
	return out
}
func init() {
	if e := registry.RegisterTokenizer("fws_kagome", func(_ map[string]interface{}, _ *registry.Cache) (analysis.Tokenizer, error) {
		return newJapanese()
	}); e != nil {
		panic(e)
	}
}
