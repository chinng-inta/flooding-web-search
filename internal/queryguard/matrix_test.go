package queryguard

import (
	"strings"
	"testing"
)

// 利用者名、場所の書き方、後ろに続くものの組み合わせで、名前の断片を送らない。
func TestUserNameCombinations(t *testing.T) {
	g := with(t, Settings{})
	for _, folder := range []string{`C:\Users\`, `c:/users/`, `C:\\Users\\`, `C:¥Users¥`, `Ｃ：＼Ｕｓｅｒｓ＼`, `C:\ユーザー\`, `D:\Documents and Settings\`, "/Users/", "/mnt/c/Users/", `\\pc\c$\Users\`, "file:///C:/Users/", "/home/"} {
		sep := "/"
		if strings.ContainsAny(folder, `\¥＼`) {
			sep = `\`
		}
		for _, name := range []string{"qzname", "山田太郎", "user山田", "山田user", "user 山田", "山田 user", "Public 山田", "qz 山田 太郎", "山田　太郎", "user.qz", "user-qz", "ユーザー山田"} {
			for _, tail := range []string{"", sep, sep + "a.txt", sep + "My Documents" + sep + "議事録.txt", " ", `"`, `" 開けない`, " | more", ": error", "\n次の行"} {
				if folder == "/home/" && strings.ContainsAny(name, " \u3000") && !strings.HasPrefix(tail, sep) && !strings.HasPrefix(tail, `"`) {
					continue // Linuxの名前は空白を含まない。区切りがなければ、後ろは説明とみなす
				}
				for _, head := range []string{"", "開けない ", "error:", "比較 /home/user/a と "} {
					in := head + folder + name + tail
					out, e := g.Apply(in)
					if e != nil {
						continue // 残りがなければ止まる
					}
					if out.Text == in || strings.Contains(out.Text, "山田") || strings.Contains(out.Text, "太郎") || strings.Contains(out.Text, "qz") {
						t.Errorf("%q: 名前が残る %q", in, out.Text)
					}
				}
			}
		}
		for _, name := range []string{"user", "Public", "%USERNAME%", "<ユーザー名>", "$USER"} {
			for _, tail := range []string{"", sep, sep + "a.txt", `"`, ": error"} {
				if in := "開けない " + folder + name + tail; strings.HasPrefix(name, "<") || !strings.Contains(folder, "pc") {
					if out, e := g.Apply(in); e != nil || out.Text != in {
						t.Errorf("%q: 説明用の名前を止める %+v %v", in, out, e)
					}
				}
			}
		}
	}
}

// 合言葉や個人情報が、どの順に並んで重なっても、断片を送らない。
func TestNeighbouringSecretsLeaveNothing(t *testing.T) {
	g := with(t, Settings{})
	open := []string{"password: qza", "password: qza qzb", "password=qzabcd", "token=qz12", "api_key: 'qz1 qz2'", "sk-qz" + strings.Repeat("a1", 12), "https://qzu:qzp@example.com/", "https://example.com/?code=qz345678", "パスワード：qzabcd", "/home/qzname/x", `C:\Users\qz 山田`}
	closed := []string{"qz@example.com", "090-1234-5678", "4111 1111 1111 1111", "10.1.1.23", "qz.corp"}
	for _, a := range append(closed[:len(closed):len(closed)], open...) {
		for _, b := range append(closed[:len(closed):len(closed)], open...) {
			for _, c := range append([]string{"", "qzend"}, closed...) {
				if c == "qzend" && !strings.Contains(strings.Join(open, "\n"), b) {
					continue // 番号やアドレスの後ろは、ふつうの語として残してよい
				}
				for _, sep := range []string{" ", "、", "　", "\n", "\t", "/", ",", ", ", ";", "|", " | ", "・", "の", "と", "(", "（", "」", "=", "&", "  -  ", "。"} {
					in := "login " + strings.TrimSuffix(a+sep+b+sep+c, sep)
					if a == open[0] && !strings.Contains(in[len("login ")+len(a):], "qz") && b == "" {
						continue
					}
					out, e := g.Apply(in)
					if e != nil {
						continue
					}
					if rest := strings.Trim(out.Text, " 、　\n\t/,;|・のと(（」=&-。"); rest != "login" {
						t.Errorf("%q: 残りが%q", in, out.Text)
					}
				}
			}
		}
	}
}

// どの記号で区切っても、並んだ番号の数字の組や、合言葉の断片を残さない。
func TestEverySeparatorLeavesNoFragment(t *testing.T) {
	g := with(t, Settings{Words: []Word{{"青空 太郎", ActionReplace, "人名"}}})
	separators := []string{"", " ", "  ", "\t", "\n", "　", "、", "。", "・", "「", "」", "（", "）", "：", "；", "→", "／", "｜", "＝", "の", "と", "は", "ー", "–", "─"}
	for r := '!'; r <= '~'; r++ {
		if r < '0' || r > '9' && r < 'A' || r > 'Z' && r < 'a' || r > 'z' {
			separators = append(separators, string(r), " "+string(r), string(r)+" ", " "+string(r)+" ")
		}
	}
	numbers := []string{"03 1234 5678", "090-1234-5678", "+1 415 555 2671", "5555 5555 5555 4444", "3782 822463 10005", "1234 5678 9018", "10.1.1.23", "qz@example.com", "qz.corp"}
	hidden := []string{"token=qz34", "password: qza", "パスワード：qzabcd", "/home/qzname/x", `C:\Users\qz 山田`, "青空太郎 token=qz34"}
	for _, a := range numbers {
		for _, sep := range separators {
			for _, b := range append(hidden, "5555 5555 5555 4444", "qz@example.com", "qz.corp") {
				for _, in := range []string{"調べる " + a + sep + b, "調べる " + b + sep + a} {
					found := len(detect(fold(in), nil))
					alone := map[bool]int{true: 1, false: 2}[len(detect(fold(a), nil)) == 1 && detect(fold(a), nil)[0] == detect(fold(b), nil)[0]]
					if found < alone {
						continue // つながって別の番号や語になり、もとの2つとは見分けられない
					}
					out, e := g.Apply(in)
					if e != nil {
						continue
					}
					for _, part := range strings.FieldsFunc(a+" "+b, func(r rune) bool { return strings.ContainsRune(" -.+@/:=\\：", r) }) {
						if len(part) >= 2 && strings.ContainsAny(part, "0123456789q") && strings.Contains(out.Text, part) {
							t.Errorf("%q: %qが残る %q", in, part, out.Text)
							break
						}
					}
				}
			}
		}
	}
}

// 取り除く範囲に守る語の一部がかかるときは、語の断片も残さない。
func TestRemovalCoversProtectedWords(t *testing.T) {
	g := with(t, Settings{Words: []Word{{"青空 qzplan", ActionReplace, "計画"}}})
	for _, in := range []string{"調べる 青空 qzplan@example.com", "調べる 青空/qzplan token=abcd"} {
		if r, e := g.Apply(in); e == nil && (strings.Contains(r.Text, "青空") || strings.Contains(r.Text, "qz")) {
			t.Errorf("%q: %q", in, r.Text)
		}
	}
}
