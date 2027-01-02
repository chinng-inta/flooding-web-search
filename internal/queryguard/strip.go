package queryguard

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// partsは文を、空白と、空白で区切らない文字（日本語など）の境目で分け、folded.runesの範囲で返す。
// 番号やアドレスは、途中で切れずに1つの範囲に収まる。
func parts(f folded) [][2]int {
	kind := func(r rune) int {
		switch {
		case unicode.IsSpace(r):
			return 0
		case unicode.IsLetter(r) && !wordy(r):
			return 1
		}
		return 2
	}
	var out [][2]int
	for i := 0; i < len(f.runes); {
		k, from := kind(f.runes[i]), i
		for i < len(f.runes) && kind(f.runes[i]) == k {
			i++
		}
		if k != 0 {
			out = append(out, [2]int{from, i})
		}
	}
	return out
}

// numericは、番号の続きになりうる範囲かを返す。句読点などが付いていてもよい。
func numeric(runes []rune) bool {
	letter := func(r rune) bool { return unicode.IsLetter(r) && r != 'ー' }
	joint := func(r rune) bool { return !strings.ContainsRune("-()+.ー", r) }
	return slices.ContainsFunc(runes, unicode.IsNumber) && !slices.ContainsFunc(runes, letter) || !slices.ContainsFunc(runes, joint)
}

// stripは、書式で見分けたものを、つながった文字ごと取り除く。残りを送ってよい形にできなければfalseを返す。
func strip(text string, allow []string) (string, bool) {
	var patterns []Pattern
	// 合言葉と名前は空白を含みうるので、最初に見つかった所から後ろをすべて取り除く。
	// ほかの種類より先に片付ける。後にすると、合言葉の一部だけが消えて、残りを見分けられなくなる。
	f := fold(text)
	s, first := normal(f), -1
	for _, p := range Patterns {
		if slices.Contains(allow, p.Kind) {
			continue
		}
		if p.start == nil {
			patterns = append(patterns, p)
		} else if at := p.start(s); at >= 0 && (first < 0 || at < first) {
			first = at
		}
	}
	if first >= 0 {
		first = utf8.RuneCountInString(s[:first]) // normalは字の数を変えないので、f.runesの位置になる
		from := first
		for _, p := range parts(f) {
			if p[0] <= first && first < p[1] {
				from = p[0]
			}
		}
		// 句読点の前は別の語。一緒に消すと、番号の最後だけが消えて、残りを見分けられなくなる。
		for i := from; i < first; i++ {
			if strings.ContainsRune("、。,;", f.runes[i]) {
				from = i + 1
			}
		}
		text = strings.TrimSpace(text[:f.at[from][0]])
	}
	// この後に新しくできた合言葉や名前は、呼んだ側の最後の検査で止まる。
	for removed := 0; ; removed++ {
		f := fold(text)
		if !suspicious(f, patterns) {
			return strings.TrimSpace(text), strings.TrimSpace(text) != ""
		}
		if removed == config.MaxQueryGuardRemovals {
			return "", false
		}
		p := parts(f)
		part := func(from, to int) folded {
			a, b := p[from][0], p[to-1][1]
			return folded{runes: f.runes[a:b], at: f.at[a:b]}
		}
		hits := func(from, to int) bool { return from < to && suspicious(part(from, to), patterns) }
		// 前から伸ばして初めて見つかる終わりと、そこから縮めて見つからなくなる始まりを探す。
		// 短い範囲から倍に広げ、長い文を何度も調べないようにする。
		lo, end := 0, 1
		for end < len(p) && !hits(0, end) {
			lo, end = end, min(end*2, len(p))
		}
		for end-lo > 1 {
			if mid := (lo + end) / 2; hits(0, mid) {
				end = mid
			} else {
				lo = mid
			}
		}
		from, hi := 0, end
		for hi-from > 1 {
			if mid := (from + hi) / 2; hits(mid, end) {
				from = mid
			} else {
				hi = mid
			}
		}
		var found []string
		if from < end && end <= len(p) {
			found = detect(part(from, end), allow)
		}
		if len(found) == 0 {
			return "", false // 空白などの区切りだけで見つかるものは、取り除く範囲を決められない
		}
		for from > 0 && numeric(f.runes[p[from-1][0]:p[from-1][1]]) {
			from--
		}
		for end < len(p) && numeric(f.runes[p[end][0]:p[end][1]]) {
			end++
		}
		start, stop := f.at[p[from][0]][0], f.at[p[end-1][1]-1][1]
		text = strings.TrimSpace(strings.TrimSpace(text[:start]) + " " + strings.TrimSpace(text[stop:]))
	}
}
