package queryguard

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

func with(t *testing.T, s Settings) *Guard {
	t.Helper()
	g, e := Open(filepath.Join(t.TempDir(), "g.json"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = g.Update(func(x *Settings) error { *x = s; return nil }); e != nil {
		t.Fatal(e)
	}
	return g
}

func TestPatterns(t *testing.T) {
	g := with(t, Settings{Stop: true})
	for text, kind := range map[string]string{
		"taro@example.com 評判":                   "email",
		"ｔａｒｏ＠ｅｘａｍｐｌｅ．ｃｏｍ":                      "email",
		"090-1234-5678 誰":                       "phone",
		"０９０ー１２３４ー５６７８":                         "phone",
		"03(1234)5678":                          "phone",
		"+81 90 1234 5678":                      "phone",
		"09012345678":                           "phone",
		"4111 1111 1111 1111":                   "card",
		"1234 5678 9018":                        "my_number",
		"sk-" + strings.Repeat("aB3", 9):        "secret",
		"error AKIA" + "IOSFODNN7EXAMPLE":       "secret",
		"password=hunter22 login":               "secret",
		"パスワード：abc12345":                        "secret",
		"https://u:pw@example.com/":             "secret",
		"192.168.10.23 つながらない":                  "internal",
		"wiki.example.corp 404":                 "internal",
		`C:\Users\tanaka\app.log not found`:     "user_path",
		"/home/tanaka/go/pkg permission denied": "user_path",
		// 利用者名が、日本語や空白を含むもの。止めない名前で始まっていても、全体で見る。
		`C:\Users\山田太郎\Documents\議事録.txt`:    "user_path",
		`C:\Users\user 山田\Documents\議事録.txt`: "user_path",
		`C:\Users\Public 太郎\x`:               "user_path",
		`C:\Users\user山田\x`:                  "user_path",
		`"C:\Users\user 山田" 開けない`:            "user_path",
		`C:\\Users\\tanaka\\x`:               "user_path",
		`C:¥Users¥山田¥x`:                      "user_path",
		`C:\ユーザー\山田太郎\x`:                     "user_path",
		`C:\Documents and Settings\tanaka\x`: "user_path",
		`C:\Users\%E5%B1%B1%E7%94%B0\x`:      "user_path",
		`C:\Users\Å.berg\x`:                  "user_path",
		"/Users/山田太郎/x":                      "user_path",
		`C:\Users\user 山田`:                   "user_path",
		`C:\Users\user山田`:                    "user_path",
		"/home/user山田":                       "user_path",
		"/home/山田":                           "user_path",
		"/home/user/a /home/tanaka/b":        "user_path",
		`C:\Users\user\a と D:\Users\山田\b`:    "user_path",
		"ta\u200bro@example.com":             "email",
		// 止めない名前のすぐ後ろや、文の終わりにあるもの。
		"host.docker.internal payroll.corp":               "internal",
		"host.docker.internal,a.svc.cluster.local,hr.lan": "internal",
		".payroll.corp":     "internal",
		"payroll.corp- x":   "internal",
		"payroll.corp. 404": "internal",
		// 番号の前後に、ほかの数字が続くもの。
		"4111 1111 1111 1111 2026":   "card",
		"2026 4111-1111-1111-1111":   "card",
		"3782 822463 10005 12":       "card",
		"1234 5678 9018 2026":        "my_number",
		"+81 90 1234 5678 2026":      "phone",
		"090-1234-5678 03-1234-5678": "phone",
	} {
		_, e := g.Apply(text)
		var b *Blocked
		if !errors.As(e, &b) || !slices.Contains(b.Kinds, kind) {
			t.Errorf("%q: %v、%sで止まらない", text, e, kind)
		}
	}
	for _, text := range []string{
		"天気 東京", "2026-12-31 23:59", "CVE-2026-12345", "1.2.3.4", "192.168.1.1 ログイン", "10.0.0.0/8", "ISBN 978-4-16-148410-0", "4901234567894",
		"kubernetes.default.svc.cluster.local", "host.docker.internal", "パスワード 安全な作り方", "password manager", "/home/user/.bashrc", "/home/user の容量", "/home/user and /home/pi/x", `C:\Users\user: access denied`, `"C:\Users\user" 移動`, `C:\Users\%USERNAME%\AppData`, `C:\Users\$env:USERNAME\x`,
		`C:\Users\<ユーザー名>\AppData`, `C:\Users\ユーザー名\AppData`, `C:\Users\All Users\x`, `C:\Users\ 配下`, "/home/${USER}/x", "/home/.../x", "/home/", "/home", "ホーム/users",
		"npm @types/node", "0120", "RFC 6265 8.5", "0.1234567890",
		"host.docker.internal gateway.docker.internal", "api.corp.example.com", "4321 8765 1234 5671 2026", "+1234567890123456789",
		"token bucket", "C++ std::vector", "東京 03 番号", "git@github",
	} {
		if r, e := g.Apply(text); e != nil || r.Text != text || r.Replaced {
			t.Errorf("%q: %v %v", text, r, e)
		}
	}
}

// 書式で見つけたものは、既定では取り除いて送る。断片を残さない。
func TestRemovesPatterns(t *testing.T) {
	g := with(t, Settings{Words: []Word{{"山田太郎", ActionReplace, "人名"}, {"社外秘", ActionBlock, ""}}})
	for in, want := range map[string]string{
		"taro@example.com 評判":                       "評判",
		"パン taro@example.com 作り方 jiro@example.org":  "パン 作り方",
		"担当090-1234-5678の評判":                        "担当 の評判",
		"会社 03 1234 5678 評判":                        "会社 評判",
		"電話 +81 90 1234 5678 9 誰":                   "電話 誰",
		"card 4111 1111 1111 1111 declined":         "card declined",
		"nginx 192.168.10.23:8080 つながらない":           "nginx つながらない",
		"login error password=correct horse staple": "login error",
		"ｅｒｒｏｒ sk-" + strings.Repeat("aB3", 9):      "ｅｒｒｏｒ",
		`not found C:\Users\taro tanaka\app.log`:    "not found",
		`開けない C:\Users\user 山田\Documents\議事録.txt`:   "開けない",
		`開けない C:\Users\山田 花子\議事録.txt 文字化け`:          "開けない",
		"login password: abc token=1234":            "login",
		"login password: abc token=1234 x":          "login",
		"山田太郎 taro@example.com 評判":                  "人名 評判",
		// 合言葉の中に、ほかの書式が混ざるもの。
		"login password: alice@example.com my phrase":     "login",
		"login password: 090-1234-5678 my phrase":         "login",
		"login password: my alice@example.com phrase":     "login",
		"login password: my phrase":                       "login",
		"a@b.example login password: c@d.example my x":    "login",
		"not found /home/taro@example.com/my x":           "not found",
		"login token=10.1.1.23 my 4111 1111 1111 1111 ab": "login",
	} {
		r, e := g.Apply(in)
		if e != nil || r.Text != want || !r.Replaced || len(r.Removed) == 0 {
			t.Errorf("%q: %+v %v、期待は%q", in, r, e, want)
		}
	}
	for _, in := range []string{"taro@example.com", "社外秘 taro@example.com", "password=hunter22", strings.Repeat("a@example.com x ", 20)} {
		if r, e := g.Apply(in); e == nil {
			t.Errorf("%q: 止めない %+v", in, r)
		}
	}
	_, _, e := g.Protect("天気", "taro@example.com ja")
	var b *Blocked
	if !errors.As(e, &b) || !slices.Equal(b.Kinds, []string{"email"}) {
		t.Error("絞り込みの個人情報を止めない", e)
	}
}

func TestWords(t *testing.T) {
	g := with(t, Settings{Words: []Word{
		{"山田 太郎", ActionReplace, "人名"}, {"プロジェクト青空", ActionBlock, ""}, {"Ann", ActionReplace, ""}, {"山田", ActionReplace, "姓"},
	}})
	for in, want := range map[string]string{
		"山田太郎 病院":           "人名 病院",
		"山田　太郎さんの病院":        "人名さんの病院",
		"山田・太郎と山田花子":        "人名と姓花子",
		"annual ann report": "annual  report",
		"ANN 評判":            "評判",
		"planner":           "planner",
	} {
		if r, e := g.Apply(in); e != nil || r.Text != want {
			t.Errorf("%q: %q %v、期待は%q", in, r.Text, e, want)
		}
	}
	for _, in := range []string{"ぷろじぇくと青空 進捗", "ﾌﾟﾛｼﾞｪｸﾄ-青空", "プロ\u200bジェクト青空", "ann"} {
		_, e := g.Apply(in)
		var b *Blocked
		if !errors.As(e, &b) || b.Kinds[0] != KindWord {
			t.Errorf("%qを止めない: %v", in, e)
		} else if strings.Contains(e.Error(), "青空") {
			t.Error("エラーに守る語が含まれる")
		}
	}
	if _, _, e := g.Protect("天気", "/山田太郎"); e == nil {
		t.Error("絞り込みの守る語を止めない")
	}
	if sent, replaced, e := g.Protect("天気", "/Technology", "ja"); e != nil || replaced || sent != "天気" {
		t.Error("普通の絞り込みを止める")
	}
}

// 止める語は、置き換える長い語に含まれていても、重なっていても、検索を止める。
func TestBlockWinsOverLongerReplacement(t *testing.T) {
	g := with(t, Settings{Words: []Word{
		{"青空", ActionBlock, ""}, {"青空計画", ActionReplace, "事業"}, {"新しい計", ActionReplace, "案"}, {"計画書", ActionBlock, ""},
		{"秘密", ActionBlock, ""},
	}})
	for _, in := range []string{"青空計画 予算", "青空", "新しい計画書", "秘 a@example.com 密 予算"} {
		if r, e := g.Apply(in); e == nil {
			t.Errorf("%q: 止めない %+v", in, r)
		}
	}
	if r, e := g.Apply("新しい計 予算"); e != nil || r.Text != "案 予算" {
		t.Error(r, e)
	}
}

// 取り除ける数は、上限ちょうどまで。
func TestRemovalLimit(t *testing.T) {
	g := with(t, Settings{})
	for n := config.MaxQueryGuardRemovals - 1; n <= config.MaxQueryGuardRemovals+1; n++ {
		r, e := g.Apply(strings.Repeat("a@example.com x ", n) + "パン")
		if ok := n <= config.MaxQueryGuardRemovals; (e == nil) != ok || ok && r.Text != strings.Repeat("x ", n)+"パン" {
			t.Error(n, r, e)
		}
	}
}

// 古い一覧をもとにした変更で、その後に足した語を消さない。
func TestStaleReplaceKeepsNewWords(t *testing.T) {
	g := with(t, Settings{Words: []Word{{"最初の語", ActionBlock, ""}}})
	old := g.Current()
	latest := g.Current()
	latest.Words = append(latest.Words, Word{"後の語", ActionBlock, ""})
	if _, e := g.Replace(latest); e != nil {
		t.Fatal(e)
	}
	old.Allow = []string{"phone"}
	for _, revision := range []string{old.Revision, ""} {
		old.Revision = revision
		if _, e := g.Replace(old); !errors.Is(e, ErrStale) {
			t.Fatal("古い一覧を受け付けた", e)
		}
	}
	if _, e := g.Apply("後の語"); e == nil {
		t.Fatal("後で足した語が消えた")
	}
	again, _ := Open(g.path)
	if again.Current().Revision != g.Current().Revision {
		t.Fatal("起動し直すと版が変わる")
	}
}

// 取り除いた結果、前後がつながって守る語になる場合は送らない。
func TestReplacementCannotCreateWord(t *testing.T) {
	g := with(t, Settings{Words: []Word{{"太郎次郎", ActionBlock, ""}, {"花子", ActionReplace, ""}}})
	if _, e := g.Apply("太郎花子次郎"); e == nil {
		t.Error("守る語がそのまま送られる")
	}
}

func TestSettingsValidation(t *testing.T) {
	g := with(t, Settings{Words: []Word{{"最初の語", ActionBlock, ""}}})
	for _, s := range []Settings{
		{Words: []Word{{"a", ActionBlock, ""}}}, {Words: []Word{{"社外秘", "", ""}}},
		{Words: []Word{{"社外秘", ActionBlock, ""}, {"社 外 秘", ActionBlock, ""}}},
		{Words: []Word{{"社外秘", ActionReplace, "これは社外秘"}}}, {Allow: []string{"nothing"}},
	} {
		if _, e := g.Update(func(x *Settings) error { *x = s; return nil }); e == nil {
			t.Errorf("受け付けた: %+v", s)
		}
	}
	if got := g.Settings().Words; len(got) != 1 || got[0].Word != "最初の語" {
		t.Errorf("失敗した変更が残る: %+v", got)
	}
}

func TestAllowAndReopen(t *testing.T) {
	g := with(t, Settings{Words: []Word{{"社外秘", ActionBlock, ""}}, Allow: []string{"phone"}})
	again, e := Open(g.path)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := again.Apply("0120-123-456"); e != nil {
		t.Errorf("許した種類を止める: %v", e)
	}
	if _, e := again.Apply("社外秘"); e == nil {
		t.Error("保存した語が効かない")
	}
	if i, e := os.Stat(g.path); e != nil || runtime.GOOS != "windows" && i.Mode().Perm()&0o077 != 0 {
		t.Errorf("ほかの利用者が読める: %v %v", i.Mode(), e)
	}
	if e := os.WriteFile(g.path, []byte(`{"words":[`), 0o600); e != nil {
		t.Fatal(e)
	}
	if _, e := Open(g.path); e == nil {
		t.Error("壊れた一覧で起動する")
	}
}

func FuzzApply(f *testing.F) {
	g, _ := Open("/nonexistent/g.json")
	_, list, _ := prepare(Settings{Words: []Word{{"山田太郎", ActionReplace, "人名"}, {"ann", ActionReplace, ""}}})
	g.list = list
	for _, s := range []string{"山田 太郎", "ﾔﾏﾀﾞ㍿ann", "\xff山田\u0301太郎", "a@b.co 090-1234-5678 x", "password: abcd efgh"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		r, e := g.Apply(s)
		if e != nil {
			return
		}
		if again, e := g.Apply(r.Text); e != nil || again.Replaced {
			t.Fatalf("送る語%qに守る語が残る", r.Text)
		}
	})
}

// 壊れた一覧を、登録なしとして使わない。
func TestOpenRejectsDamagedFile(t *testing.T) {
	for raw, ok := range map[string]bool{
		`{"words":[],"allow":[]}`: true, `{"words":[],"allow":[]}` + "\n": true,
		``: false, `null`: false, `{}`: false, `{"words":null,"allow":[]}`: false, `{"words":[],"allow":[]}{"words":[{"word":"secretname","action":"block"}]}`: false, `{"words":[],"allow":[]} null`: false,
	} {
		path := filepath.Join(t.TempDir(), "query-guard.json")
		if e := os.WriteFile(path, []byte(raw), 0o600); e != nil {
			t.Fatal(e)
		}
		if _, e := Open(path); (e == nil) != ok {
			t.Errorf("%q: %v", raw, e)
		}
	}
}

// 止める名前だけを取り除き、調べたい公開の名前は残す。
func TestStripKeepsPublicHost(t *testing.T) {
	g := with(t, Settings{})
	if r, e := g.Apply("host.docker.internal payroll.corp"); e != nil || r.Text != "host.docker.internal" {
		t.Fatal(r, e)
	}
}
