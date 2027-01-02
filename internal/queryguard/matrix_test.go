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
				for _, sep := range []string{" ", "、", "　", "\n"} {
					in := "login " + strings.TrimSuffix(a+sep+b+sep+c, sep)
					if a == open[0] && !strings.Contains(in[len("login ")+len(a):], "qz") && b == "" {
						continue
					}
					out, e := g.Apply(in)
					if e != nil {
						continue
					}
					if rest := strings.Trim(out.Text, " 、　\n"); rest != "login" {
						t.Errorf("%q: 残りが%q", in, out.Text)
					}
				}
			}
		}
	}
}
