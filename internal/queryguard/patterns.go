package queryguard

import (
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Patternは、書式から見分ける種類。
type Pattern struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// findは、見つけたものの範囲をすべて返す。範囲は、foldとnormalを通した文のバイトの位置。
	find func(string) []span
	// openは、どこまでが合言葉や名前かを決められず、最初に見つかった所から後ろをすべて取り除くこと。
	open bool
}

type span struct{ from, to int }

// Patternsは画面と文書に並べる順。名前や住所は書式で見分けられないので、守る語に登録してもらう。
var Patterns = []Pattern{
	{"email", "メールアドレスらしい文字列", findEmails, false},
	{"phone", "電話番号らしい数字", findPhones, false},
	{"card", "カード番号らしい数字", findCards, false},
	{"my_number", "マイナンバーらしい数字", findMyNumbers, false},
	{"secret", "パスワードやAPIキーらしい文字列", findSecret, true},
	{"internal", "内部のアドレスやホスト名らしい文字列", findInternal, false},
	{"user_path", "利用者名を含むファイルの場所", findUserPath, true},
}

// Labelは種類の呼び名を返す。
func Label(kind string) string {
	for _, p := range Patterns {
		if p.Kind == kind {
			return p.Label
		}
	}
	return "守る語に登録した語"
}

// dashesは、数字の区切りに使われる横線をそろえる。「ー」は数字の間にあるときだけ直す。
var dashes = strings.NewReplacer("‐", "-", "‑", "-", "‒", "-", "–", "-", "—", "-", "―", "-", "−", "-")
var longDash = regexp.MustCompile(`([0-9])ー([0-9])`)

// normalは、書式を調べるために、数字の区切りをそろえた文を返す。
func normal(f folded) string {
	s := dashes.Replace(string(f.runes))
	// 重なる一致は1回で直らないので、2回行う。
	return longDash.ReplaceAllString(longDash.ReplaceAllString(s, "$1-$2"), "$1-$2")
}

func detect(f folded, allow []string) []string {
	s := normal(f)
	var out []string
	for _, p := range Patterns {
		if !slices.Contains(allow, p.Kind) && len(p.find(s)) > 0 {
			out = append(out, p.Kind)
		}
	}
	return out
}

// 以下は、foldで小文字にそろえた文を受け取る。
var (
	emailPattern = regexp.MustCompile(`[a-z0-9._%+-]+@[a-z0-9-]+(\.[a-z0-9-]+)+`)
	// 国内の番号は区切りの有無を問わず10〜11桁。国番号つきは「+」で始まるものだけを見る。
	phonePattern = regexp.MustCompile(`(?:^|[^0-9.])(0[0-9]{1,4}[- ()]{1,2}[0-9]{1,4}[- ()]{1,2}[0-9]{3,4}|0[0-9]{9,10}|\+[1-9][0-9 ()-]{8,18}[0-9])(?:$|[^0-9])`)
	digitRun     = regexp.MustCompile(`[0-9]+(?:[ -][0-9]+)*`)
	tokenPattern = regexp.MustCompile(`(?:^|[^a-z0-9])(sk-[a-z0-9_-]{20,}|gh[pousr]_[a-z0-9]{20,}|github_pat_[a-z0-9_]{20,}|glpat-[a-z0-9_-]{16,}|a[ks]ia[0-9a-z]{16}|aiza[0-9a-z_-]{30,}|xox[abprs]-[a-z0-9-]{10,}|eyj[a-z0-9_-]{8,}\.eyj[a-z0-9_-]{8,}|jev_[a-z0-9]{20,})|-----begin [a-z ]*private key`)
	// 短い値も見る。見逃すと、合言葉の最初の語だけが残ることがある。
	assigned     = regexp.MustCompile(`(?:password|passwd|pwd|secret|api[_-]?key|access[_-]?key|token|ぱすわあど|ぱすわーど|暗証番号)["']?\s*[=:]\s*["']?[^\s"']`)
	urlUser      = regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^\s/@:]*:[^\s/@]+@`)
	urlSecret    = regexp.MustCompile(`[?&](?:sig|signature|code|auth|session|sessionid)=[^\s&]{8,}`)
	address      = regexp.MustCompile(`[0-9]{1,3}(?:\.[0-9]{1,3}){3}`)
	internalHost = regexp.MustCompile(`(?:^|[^a-z0-9.-])[.-]*((?:[a-z0-9-]+\.)+(?:internal|corp|lan|intranet|local|localdomain|home\.arpa))[.-]*(?:$|[^a-z0-9.-])`)
	// 利用者ごとのフォルダーの親。日本語の環境では「\」が「¥」になることがあり、プログラムの中では2つ重なる。
	homes = regexp.MustCompile(`[\\/¥₩]+(home|users|ゆーざー|documents and settings)[\\/¥₩]+`)
)

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func findEmails(s string) (out []span) {
	for _, m := range emailPattern.FindAllStringIndex(s, -1) {
		out = append(out, span{m[0], m[1]})
	}
	return out
}

func findPhones(s string) (out []span) {
	for at := 0; at < len(s); {
		m := phonePattern.FindStringSubmatchIndex(s[at:])
		if m == nil {
			break
		}
		from, to := at+m[2], at+m[3]
		found := s[from:to]
		n := len(digits(found))
		if found[0] == '+' && worldPhone(found) || found[0] == '0' && (n == 10 || n == 11) {
			out = append(out, span{from, to})
			at = to
		} else {
			at = from + 1
		}
	}
	return out
}

// worldPhoneは、国番号つきの番号かを返す。後ろに年などの数字が続いていても、区切りまでの9〜15桁で見分ける。
func worldPhone(s string) bool {
	n := 0
	for i := 1; i <= len(s); i++ {
		if i < len(s) && s[i] >= '0' && s[i] <= '9' {
			n++
		} else if n >= 9 && n <= 15 {
			return true
		}
	}
	return false
}

// findNumbersは、続く数字の全体と、その中にある、よく使う区切り方の番号のうち、okなものを返す。
// 前後に年などの数字が並んでいても、番号だけを取り出して調べるため。
func findNumbers(s string, ok func(string) bool, shapes ...[]int) (out []span) {
	for _, run := range digitRun.FindAllStringIndex(s, -1) {
		if ok(digits(s[run[0]:run[1]])) {
			out = append(out, span{run[0], run[1]})
		}
		var groups []string
		var at []int
		for i := run[0]; i < run[1]; i++ {
			if s[i] == ' ' || s[i] == '-' {
				continue
			}
			from := i
			for i < run[1] && s[i] != ' ' && s[i] != '-' {
				i++
			}
			groups, at = append(groups, s[from:i]), append(at, from)
		}
		for i := range groups {
			for _, shape := range shapes {
				if last := i + len(shape) - 1; last < len(groups) && fits(groups[i:], shape) && ok(strings.Join(groups[i:last+1], "")) {
					out = append(out, span{at[i], at[last] + len(groups[last])})
				}
			}
		}
	}
	return out
}

func fits(groups []string, shape []int) bool {
	for i, n := range shape {
		if len(groups[i]) != n {
			return false
		}
	}
	return true
}

func findCards(s string) []span {
	return findNumbers(s, func(d string) bool {
		return (len(d) == 16 && strings.ContainsRune("23456", rune(d[0])) ||
			len(d) == 15 && (strings.HasPrefix(d, "34") || strings.HasPrefix(d, "37")) ||
			len(d) == 14 && (strings.HasPrefix(d, "30") || strings.HasPrefix(d, "36") || strings.HasPrefix(d, "38"))) && luhn(d)
	}, []int{4, 4, 4, 4}, []int{4, 6, 5}, []int{4, 6, 4}, []int{16}, []int{15}, []int{14})
}

func luhn(d string) bool {
	sum := 0
	for i := range len(d) {
		n := int(d[len(d)-1-i] - '0')
		if i%2 == 1 {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
	}
	return sum%10 == 0
}

func findMyNumbers(s string) []span {
	return findNumbers(s, isMyNumber, []int{4, 4, 4}, []int{12})
}

// isMyNumberは、12桁のうち検査用の数字まで合うものだけを見る。
func isMyNumber(d string) bool {
	if len(d) != 12 {
		return false
	}
	sum := 0
	for i := 1; i <= 11; i++ {
		weight := i + 1
		if i > 6 {
			weight = i - 5
		}
		sum += int(d[11-i]-'0') * weight
	}
	check := 11 - sum%11
	if check > 9 {
		check = 0
	}
	return check == int(d[11]-'0')
}

// findSecretは、合言葉のうち最初のものの始まりから、文の終わりまでを返す。
func findSecret(s string) []span {
	first := len(s)
	for _, p := range []*regexp.Regexp{tokenPattern, assigned, urlUser, urlSecret} {
		m := p.FindStringSubmatchIndex(s)
		if m == nil {
			continue
		}
		at := m[0]
		if len(m) > 2 && m[2] >= 0 {
			at = m[2] // 前の字を含めない
		}
		first = min(first, at)
	}
	if first == len(s) {
		return nil
	}
	return []span{{first, len(s)}}
}

// 説明書に広く載っている名前は、調べものに使うので止めない。
var publicHosts = []string{"metadata.google.internal", "host.docker.internal", "gateway.docker.internal", "svc.cluster.local", "cluster.local", "localhost.localdomain", "raspberrypi.local"}

func findInternal(s string) (out []span) {
	for _, m := range address.FindAllStringIndex(s, -1) {
		ip, e := netip.ParseAddr(s[m[0]:m[1]])
		if e != nil || !ip.IsPrivate() {
			continue
		}
		b := ip.As4()
		// ルーターの初期値や網の表記として広く使われるものは止めない。
		if b[3] != 0 && b[3] != 1 && b[3] != 254 && b[3] != 255 {
			out = append(out, span{m[0], m[1]})
		}
	}
	for at := 0; ; {
		m := internalHost.FindStringSubmatchIndex(s[at:])
		if m == nil {
			return out
		}
		from, to := at+m[2], at+m[3]
		if host := s[from:to]; !slices.Contains(publicHosts, host) && !strings.HasSuffix(host, ".svc.cluster.local") {
			out = append(out, span{from, to})
		}
		at = to // 後ろの区切りは、次の名前の前の区切りでもあるので残す
	}
}

var publicUsers = []string{"user", "username", "users", "you", "yourname", "your-name", "me", "root", "runner", "ubuntu", "pi", "public", "default", "linuxbrew", "node", "shared", "name", "env",
	"all users", "default user", "user name", "your name", "ゆーざー", "ゆーざ", "ゆーざー名", "ゆーざ名", "利用者名", "名前"} // foldで変えた後の形

// findUserPathは、利用者名を含む場所のうち、最初のものの始まりから、文の終わりまでを返す。
func findUserPath(s string) []span {
	for from := 0; ; {
		m := homes.FindStringSubmatchIndex(s[from:])
		if m == nil {
			return nil
		}
		end := from + m[1]
		if name := userName(s[end:], s[from+m[2]:from+m[3]] == "home"); name != "" && !slices.Contains(publicUsers, name) {
			return []span{{from + m[0], len(s)}}
		}
		_, n := utf8.DecodeLastRuneInString(s[:end])
		from = end - n // 最後の区切りは、次の場所の始まりでもあるので残す
	}
}

// userNameは、フォルダーの親に続く利用者名を返す。利用者名がなければ空。
// WindowsとmacOSの名前は空白を含みうるので、次の区切りか文の終わりまでを1つの名前とみなす。
// 「user 山田」を「user」と見て通すより、後ろの説明まで名前とみなして取り除くほうを選ぶ。
// Linuxの名前（unix）は空白を含まないので、区切りが続かなければ最初の語だけで見て、「/home/user の容量」を通す。
func userName(s string, unix bool) string {
	if s == "" || unicode.IsSpace(rune(s[0])) {
		return "" // 名前は空白で始まらない
	}
	name, rest := s, ""
	if i := strings.IndexAny(s, `\/¥₩"*?<>|:`+"\n"); i >= 0 {
		name, rest = s[:i], s[i:]
	}
	if unix && (rest == "" || rest[0] == ':' || strings.TrimSpace(name) != name) {
		if words := strings.Fields(name); len(words) > 0 {
			name = words[0]
		}
	}
	return bare(name)
}

// bareは、%USERNAME%や$USERのような、置き換える場所を表す記号を外す。
func bare(name string) string { return strings.Trim(name, " .,;()[]{}%$'`、。「」") }
