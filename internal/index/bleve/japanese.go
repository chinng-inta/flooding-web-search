package bleve

import (
	"strings"
	"sync"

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

func (j *japanese) Tokenize(input []byte) analysis.TokenStream {
	j.mu.Lock()
	defer j.mu.Unlock()
	text := string(input)
	offset := 0
	var out analysis.TokenStream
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
		start := offset + at
		end := start + len(t.Surface)
		offset = end
		out = append(out, &analysis.Token{Term: []byte(strings.ToLower(t.Surface)), Start: start, End: end, Position: len(out) + 1, Type: analysis.Ideographic})
	}
	return out
}
func init() {
	if e := registry.RegisterTokenizer("fws_kagome", func(_ map[string]interface{}, _ *registry.Cache) (analysis.Tokenizer, error) {
		d, e := dictionary.Current()
		if e != nil {
			return nil, e
		}
		t, e := tokenizer.New(d, tokenizer.OmitBosEos())
		if e != nil {
			return nil, e
		}
		return &japanese{t: t}, nil
	}); e != nil {
		panic(e)
	}
}
