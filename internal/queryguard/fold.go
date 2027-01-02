package queryguard

import (
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// foldedは、全角・半角、大文字・小文字、ひらがな・カタカナの違いをなくした文。
// at[i]は、runes[i]の元の文での範囲。
type folded struct {
	runes []rune
	at    [][2]int
}

// foldは照合用の文を作る。見た目に出ない字は取り除き、語の途中に挟んでも見つけられるようにする。
func fold(s string) folded {
	var f folded
	var it norm.Iter
	it.InitString(norm.NFKC, s)
	for start := 0; !it.Done(); {
		segment := string(it.Next())
		end := it.Pos()
		for _, r := range segment {
			if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r) {
				continue
			}
			f.runes = append(f.runes, foldRune(r))
			f.at = append(f.at, [2]int{start, end})
		}
		start = end
	}
	return f
}

func foldRune(r rune) rune {
	if r >= 'ァ' && r <= 'ヶ' {
		return r - ('ァ' - 'ぁ')
	}
	return unicode.ToLower(r)
}

// keysは、空白と記号を除いた字を返す。
func (f folded) keys() []rune {
	out := make([]rune, 0, len(f.runes))
	for _, r := range f.runes {
		if significant(r) {
			out = append(out, r)
		}
	}
	return out
}

func significant(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) }

// wordyは、空白で区切って書く文字かを返す。こうした語は、別の語の一部とは一致させない。
func wordy(r rune) bool {
	return unicode.IsNumber(r) || unicode.IsLetter(r) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar) && r != 'ー'
}

type match struct {
	word       word
	start, end int
}

// findは、守る語が現れる範囲を、元の文の位置で前から順に返す。範囲は重ならない。
// 間に空白や記号を挟んだ語も見つける。
func find(f folded, list []word) []match {
	index := make([]int, 0, len(f.runes))
	for i, r := range f.runes {
		if significant(r) {
			index = append(index, i)
		}
	}
	// 1字が複数の字に展開されることがあるため、範囲が前の一致と重ならないことも確かめる。
	edge := func(a, b int) bool { // aとbは隣り合う字の番号。語の切れ目ならtrue
		return a < 0 || b >= len(index) || index[b]-index[a] > 1 || !wordy(f.runes[index[a]]) || !wordy(f.runes[index[b]])
	}
	var out []match
	last := 0
next:
	for i := 0; i < len(index); {
		for _, w := range list {
			n := len(w.key)
			if i+n > len(index) || !edge(i-1, i) || !edge(i+n-1, i+n) {
				continue
			}
			same := true
			for k := range w.key {
				if f.runes[index[i+k]] != w.key[k] {
					same = false
					break
				}
			}
			start, end := f.at[index[i]][0], f.at[index[i+n-1]][1]
			if !same || start < last {
				continue
			}
			out = append(out, match{w, start, end})
			last = end
			i += n
			continue next
		}
		i++
	}
	return out
}
