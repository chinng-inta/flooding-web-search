package queryguard

import (
	"slices"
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

// numericは、番号の続きになりうる範囲かを返す。
func numeric(runes []rune) bool {
	return !slices.ContainsFunc(runes, func(r rune) bool { return !unicode.IsNumber(r) && !strings.ContainsRune("-()+.ー", r) })
}

// stripは、書式で見分けたものを、つながった文字ごと取り除く。残りを送ってよい形にできなければfalseを返す。
func strip(text string, allow []string) (string, bool) {
	for removed := 0; ; removed++ {
		f := fold(text)
		if len(detect(f, allow)) == 0 {
			return strings.TrimSpace(text), strings.TrimSpace(text) != ""
		}
		if removed == config.MaxQueryGuardRemovals {
			return "", false
		}
		p := parts(f)
		hits := func(from, to int) []string {
			if from >= to {
				return nil
			}
			a, b := p[from][0], p[to-1][1]
			return detect(folded{runes: f.runes[a:b], at: f.at[a:b]}, allow)
		}
		// 前から伸ばして初めて見つかる終わりと、そこから縮めて見つからなくなる始まりを探す。
		// 短い範囲から倍に広げ、長い文を何度も調べないようにする。
		lo, end := 0, 1
		for end < len(p) && len(hits(0, end)) == 0 {
			lo, end = end, min(end*2, len(p))
		}
		for end-lo > 1 {
			if mid := (lo + end) / 2; len(hits(0, mid)) > 0 {
				end = mid
			} else {
				lo = mid
			}
		}
		from, hi := 0, end
		for hi-from > 1 {
			if mid := (from + hi) / 2; len(hits(mid, end)) > 0 {
				from = mid
			} else {
				hi = mid
			}
		}
		found := hits(from, end)
		if len(found) == 0 {
			return "", false // 空白などの区切りだけで見つかるものは、取り除く範囲を決められない
		}
		if slices.Contains(found, "secret") || slices.Contains(found, "user_path") {
			end = len(p) // 合言葉や名前は空白を含みうるので、後ろをすべて取り除く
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
