package queryguard

import (
	"slices"
	"sort"
	"strings"
	"unicode"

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

// removalsは、取り除く範囲を、元の文のバイトの位置で、前から順に重ねずに返す。
// 元の文で見つけた範囲をすべて集め、重なりをまとめてから返す。1つずつ取り除くと、
// 先に消したものが隣の番号の一部を巻き込み、残りを番号と見分けられなくなる。
// wordsは守る語の範囲。取り除く範囲にかかる語は、断片を残さないよう全体を含める。
func removals(f folded, allow []string, words []match) []span {
	s, p := normal(f), parts(f)
	// 正規表現が返すバイトの位置を、f.runesの位置に直す。normalは字の数を変えない。
	position := make([]int, len(s)+1)
	n := 0
	for i := range s {
		position[i] = n
		n++
	}
	position[len(s)] = n
	holds := func(at int) int { // atを含む範囲の番号
		return sort.Search(len(p), func(i int) bool { return p[i][1] > at })
	}
	var out []span
	for _, kind := range Patterns {
		if slices.Contains(allow, kind.Kind) {
			continue
		}
		for _, found := range kind.find(s) {
			start, stop := position[found.from], position[found.to]
			first, last := holds(start), holds(stop-1)
			if first == len(p) {
				continue
			}
			from, to := min(start, p[first][0]), len(f.runes)
			if kind.open {
				// 句読点の前は別の語なので残す。
				for i := from; i < start; i++ {
					if strings.ContainsRune("、。,;", f.runes[i]) {
						from = i + 1
					}
				}
			} else {
				for first > 0 && numeric(f.runes[p[first-1][0]:p[first-1][1]]) {
					first--
				}
				for last+1 < len(p) && numeric(f.runes[p[last+1][0]:p[last+1][1]]) {
					last++
				}
				from, to = p[first][0], p[last][1]
			}
			out = append(out, span{f.at[from][0], f.at[to-1][1]})
		}
	}
	for _, w := range words {
		if slices.ContainsFunc(out, func(r span) bool { return w.start < r.to && r.from < w.end }) {
			out = append(out, span{w.start, w.end})
		}
	}
	slices.SortFunc(out, func(a, b span) int { return a.from - b.from })
	merged := out[:0]
	for _, r := range out {
		if n := len(merged); n > 0 && r.from <= merged[n-1].to {
			merged[n-1].to = max(merged[n-1].to, r.to)
		} else {
			merged = append(merged, r)
		}
	}
	return merged
}

// stripは、書式で見分けたものを、つながった文字ごと取り除く。残りを送ってよい形にできなければfalseを返す。
// 取り除いた後で前後が並び、新しく番号などができた場合は、呼んだ側の最後の検査で止まる。
func strip(text string, f folded, allow []string, words []match) (string, bool) {
	cut := removals(f, allow, words)
	if len(cut) == 0 || len(cut) > config.MaxQueryGuardRemovals {
		return "", false
	}
	var kept []string
	at := 0
	for _, r := range append(cut, span{len(text), len(text)}) {
		if piece := strings.TrimSpace(text[at:r.from]); piece != "" {
			kept = append(kept, piece)
		}
		at = r.to
	}
	return strings.Join(kept, " "), len(kept) > 0
}
