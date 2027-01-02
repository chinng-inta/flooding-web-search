// Package queryguardは、検索語を他のピアへ送る前に、手元で止めるか置き換える（ADR-0020）。
// 判定は手元だけで行い、登録した語も見つけた内容も、外へ送らず、ログにも残さない。
package queryguard

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/chinng-inta/flooding-web-search/internal/atomicfile"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/strictjson"
)

// KindWordは、利用者が登録した語を表す。ほかの種類は、書式から見分ける（patterns.go）。
const KindWord = "word"

const (
	ActionBlock   = "block"
	ActionReplace = "replace"
)

// Wordは守る語。replaceでは、Replaceに置き換えてから送る。空なら取り除く。
type Word struct {
	Word    string `json:"word"`
	Action  string `json:"action"`
	Replace string `json:"replace,omitempty"`
}

// Settingsは保存する内容。Allowには、止めなくてよい書式の種類を並べる。
type Settings struct {
	Words []Word   `json:"words"`
	Allow []string `json:"allow"`
	// Stopは、書式で見つけたものを取り除かずに、検索を止める。
	Stop bool `json:"stop,omitempty"`
}

// Blockedは、送らずに止めた理由。登録した語や見つけた文字列は含めない。
type Blocked struct{ Kinds []string }

func (b *Blocked) Error() string {
	labels := make([]string, len(b.Kinds))
	for i, k := range b.Kinds {
		labels[i] = Label(k)
	}
	return fmt.Sprintf("検索語に%sが含まれるため、送らずに止めました。その部分を一般的な語に変えてください", strings.Join(labels, "、"))
}

// Resultは、実際に送る検索語と、置き換えたかどうか。
type Result struct {
	Text     string
	Replaced bool
	// Removedは、書式で見つけて取り除いた種類。
	Removed []string
}

type word struct {
	Word
	key []rune
}

// Guardは複数の検索から同時に使える。
type Guard struct {
	path string
	save sync.Mutex // 保存の順番を守る
	mu   sync.RWMutex
	set  Settings
	list []word
	// blocksは、listのうち検索を止める語だけ。
	blocks []word
}

// Openは保存した内容を読む。ファイルがなければ、登録なしで始める。
func Open(path string) (*Guard, error) {
	g := &Guard{path: path, set: Settings{Words: []Word{}, Allow: []string{}}}
	f, e := os.Open(path)
	if errors.Is(e, fs.ErrNotExist) {
		return g, nil
	}
	if e != nil {
		return nil, fmt.Errorf("守る語の一覧を読めません: %w", e)
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, config.MaxQueryGuardFileBytes+1))
	if e != nil {
		return nil, fmt.Errorf("守る語の一覧を読めません: %w", e)
	}
	var s Settings
	if len(raw) > config.MaxQueryGuardFileBytes {
		e = errors.New("大きすぎます")
	} else if e = strictjson.Object(raw, &s); e == nil && s.Words == nil {
		e = errors.New("wordsがありません") // 登録がなくても、保存するときは空の一覧を書く
	}
	if e == nil {
		s, g.list, e = prepare(s)
	}
	if e != nil {
		// 守られないまま検索を続けないよう、起動を止める。
		return nil, fmt.Errorf("守る語の一覧 %s が壊れています。直すか、別の名前に変えてから起動してください: %w", path, e)
	}
	g.set, g.blocks = s, blocking(g.list)
	return g, nil
}

// Settingsは今の内容の写しを返す。
func (g *Guard) Settings() Settings {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return Settings{Words: slices.Clone(g.set.Words), Allow: slices.Clone(g.set.Allow), Stop: g.set.Stop}
}

// Updateは今の内容を書き換えて保存する。保存できたときだけ、次の検索から効く。
func (g *Guard) Update(change func(*Settings) error) (Settings, error) {
	g.save.Lock()
	defer g.save.Unlock()
	s := g.Settings()
	if e := change(&s); e != nil {
		return Settings{}, e
	}
	s, list, e := prepare(s)
	if e != nil {
		return Settings{}, e
	}
	raw, e := json.MarshalIndent(s, "", "  ")
	if e != nil {
		return Settings{}, e
	}
	if len(raw) >= config.MaxQueryGuardFileBytes {
		return Settings{}, errors.New("守る語の一覧が大きすぎます")
	}
	if e = atomicfile.Write(g.path, append(raw, '\n')); e != nil {
		return Settings{}, &SaveError{e}
	}
	g.mu.Lock()
	g.set, g.list, g.blocks = s, list, blocking(list)
	g.mu.Unlock()
	return g.Settings(), nil
}

// Revisedは、内容と、その版。
type Revised struct {
	Settings
	Revision string `json:"revision"`
}

// ErrStaleは、見てから変えるまでの間に、ほかの画面やコマンドが内容を変えたことを表す。
var ErrStale = errors.New("守る語の設定が、ほかで変わりました。今の内容を見てから、もう一度変えてください")

// Currentは今の内容を、版と一緒に返す。
func (g *Guard) Current() Revised { return revised(g.Settings()) }

func revised(s Settings) Revised {
	raw, _ := json.Marshal(s) // 文字列と真偽だけなので、必ず書き出せる
	sum := sha256.Sum256(raw)
	return Revised{s, hex.EncodeToString(sum[:])}
}

// Replaceは、nextの版が今の内容と同じときだけ、nextに置き換える。古い一覧で、ほかで足した語を消さないため。
func (g *Guard) Replace(next Revised) (Revised, error) {
	s, e := g.Update(func(now *Settings) error {
		if revised(*now).Revision != next.Revision {
			return ErrStale
		}
		*now = next.Settings
		return nil
	})
	return revised(s), e
}

// SaveErrorは、内容ではなく保存に失敗したことを表す。
type SaveError struct{ Err error }

func (e *SaveError) Error() string {
	return "守る語の一覧を保存できません: " + e.Err.Error()
}
func (e *SaveError) Unwrap() error { return e.Err }

func blocking(list []word) []word {
	return slices.DeleteFunc(slices.Clone(list), func(w word) bool { return w.Action != ActionBlock })
}

// prepareは内容を確かめ、照合用の形を作る。長い語を先に調べる。
func prepare(s Settings) (Settings, []word, error) {
	out := Settings{Words: []Word{}, Allow: []string{}, Stop: s.Stop}
	for _, k := range s.Allow {
		if !slices.ContainsFunc(Patterns, func(p Pattern) bool { return p.Kind == k }) {
			return out, nil, fmt.Errorf("種類 %q はありません", k)
		}
		if !slices.Contains(out.Allow, k) {
			out.Allow = append(out.Allow, k)
		}
	}
	if len(s.Words) > config.MaxQueryGuardWords {
		return out, nil, fmt.Errorf("守る語は%d件までです", config.MaxQueryGuardWords)
	}
	list := make([]word, 0, len(s.Words))
	seen := map[string]bool{}
	for i, w := range s.Words {
		w.Word, w.Replace = strings.TrimSpace(w.Word), strings.TrimSpace(w.Replace)
		if !utf8.ValidString(w.Word) || !utf8.ValidString(w.Replace) || len(w.Word) > config.MaxQueryGuardWordBytes || len(w.Replace) > config.MaxQueryGuardWordBytes {
			return out, nil, fmt.Errorf("守る語の%d件目が不正か、長すぎます", i+1)
		}
		key := fold(w.Word).keys()
		if len(key) < 2 {
			return out, nil, fmt.Errorf("守る語の%d件目が短すぎます。記号と空白を除いて2文字以上にしてください", i+1)
		}
		switch w.Action {
		case ActionBlock:
			w.Replace = ""
		case ActionReplace:
		default:
			return out, nil, fmt.Errorf("守る語の%d件目のactionは、blockかreplaceです", i+1)
		}
		if seen[string(key)] {
			return out, nil, fmt.Errorf("守る語の%d件目は、ほかの語と重なっています", i+1)
		}
		seen[string(key)] = true
		out.Words = append(out.Words, w)
		list = append(list, word{w, key})
	}
	slices.SortStableFunc(list, func(a, b word) int { return len(b.key) - len(a.key) })
	for i, w := range out.Words {
		if w.Replace != "" && len(find(fold(w.Replace), list)) > 0 {
			return out, nil, fmt.Errorf("守る語の%d件目は、置き換えた後の語にも守る語が含まれます", i+1)
		}
	}
	return out, list, nil
}

// Applyは、送る検索語を返す。止める場合のエラーは*Blocked。
func (g *Guard) Apply(text string) (Result, error) {
	if g == nil {
		return Result{Text: text}, nil
	}
	g.mu.RLock()
	list, blocks, allow, stop := g.list, g.blocks, g.set.Allow, g.set.Stop
	g.mu.RUnlock()
	f := fold(text)
	matches := find(f, list)
	// 止める語は、長い語の置き換えに含まれていても、重なっていても見つける。
	blocked := len(find(f, blocks)) > 0
	// 語を置き換える前の文で書式を調べる。置き換えで書式が崩れ、残りが送られるのを防ぐ。
	removed := detect(f, allow)
	if blocked || stop && len(removed) > 0 {
		kinds := []string{}
		if blocked {
			kinds = append(kinds, KindWord)
		}
		return Result{}, &Blocked{append(kinds, removed...)}
	}
	if len(removed) > 0 {
		var ok bool
		if text, ok = strip(text, f, allow, matches); !ok {
			return Result{}, &Blocked{removed}
		}
		f = fold(text)
		if len(find(f, blocks)) > 0 {
			return Result{}, &Blocked{[]string{KindWord}} // 取り除いて前後が並び、止める語になった
		}
		matches = find(f, list)
	}
	if len(matches) == 0 && len(removed) == 0 {
		return Result{Text: text}, nil
	}
	var b strings.Builder
	at := 0
	for _, m := range matches {
		b.WriteString(text[at:m.start])
		b.WriteString(m.word.Replace)
		at = m.end
	}
	b.WriteString(text[at:])
	out := strings.TrimSpace(b.String())
	if out == "" {
		if len(removed) == 0 {
			removed = []string{KindWord}
		}
		return Result{}, &Blocked{removed}
	}
	// 置き換えた結果、前後の字とつながって守る語になった場合は送らない。
	f = fold(out)
	if len(find(f, list)) > 0 {
		return Result{}, &Blocked{[]string{KindWord}}
	}
	if kinds := detect(f, allow); len(kinds) > 0 {
		return Result{}, &Blocked{kinds}
	}
	return Result{Text: out, Replaced: true, Removed: removed}, nil
}

// Protectは、送る検索語を返す。fixedは書き換えられない値（言語や分類の指定）で、守る語があれば止める。
func (g *Guard) Protect(text string, fixed ...string) (string, bool, error) {
	for _, value := range fixed {
		r, e := g.Apply(value)
		if e == nil && r.Replaced {
			kinds := r.Removed
			if len(kinds) == 0 {
				kinds = []string{KindWord}
			}
			e = &Blocked{kinds}
		}
		if e != nil {
			return "", false, e
		}
	}
	r, e := g.Apply(text)
	return r.Text, r.Replaced, e
}
