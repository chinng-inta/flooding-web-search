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
	match func(string) bool
	// startは、後ろをすべて取り除く種類で、最初に見つかる位置を返す。なければ-1。どこまでが合言葉や名前かは決められない。
	start func(string) int
}

// Patternsは画面と文書に並べる順。名前や住所は書式で見分けられないので、守る語に登録してもらう。
var Patterns = []Pattern{
	{"email", "メールアドレスらしい文字列", emailPattern.MatchString, nil},
	{"phone", "電話番号らしい数字", isPhone, nil},
	{"card", "カード番号らしい数字", isCard, nil},
	{"my_number", "マイナンバーらしい数字", isMyNumber, nil},
	{"secret", "パスワードやAPIキーらしい文字列", isSecret, secretStart},
	{"internal", "内部のアドレスやホスト名らしい文字列", isInternal, nil},
	{"user_path", "利用者名を含むファイルの場所", isUserPath, userPathStart},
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

// suspiciousは、patternsのどれか1つでも見つかるかを返す。見つかった時点で調べ終えるので、detectより速い。
// 見つけた書式は先頭へ移す。同じ書式が続く長い文で、ほかの書式を何度も調べないため。
func suspicious(f folded, patterns []Pattern) bool {
	s := normal(f)
	for i, p := range patterns {
		if p.match(s) {
			copy(patterns[1:i+1], patterns[:i])
			patterns[0] = p
			return true
		}
	}
	return false
}

func detect(f folded, allow []string) []string {
	s := normal(f)
	var out []string
	for _, p := range Patterns {
		if !slices.Contains(allow, p.Kind) && p.match(s) {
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
	internalHost = regexp.MustCompile(`(?:^|[^a-z0-9.-])((?:[a-z0-9-]+\.)+(?:internal|corp|lan|intranet|local|localdomain|home\.arpa))\.?(?:$|[^a-z0-9.-])`)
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

func isPhone(s string) bool {
	for len(s) > 0 {
		m := phonePattern.FindStringSubmatchIndex(s)
		if m == nil {
			return false
		}
		found := s[m[2]:m[3]]
		n := len(digits(found))
		if found[0] == '+' && worldPhone(found) || found[0] == '0' && (n == 10 || n == 11) {
			return true
		}
		s = s[m[2]+1:]
	}
	return false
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

// numbersは、続く数字の全体と、その中にある、よく使う区切り方の番号を返す。
// 前後に年などの数字が並んでいても、番号だけを取り出して調べるため。
func numbers(s string, shapes ...[]int) []string {
	var out []string
	for _, run := range digitRun.FindAllString(s, -1) {
		out = append(out, digits(run))
		groups := strings.FieldsFunc(run, func(r rune) bool { return r == ' ' || r == '-' })
		for i := range groups {
			for _, shape := range shapes {
				if i+len(shape) <= len(groups) && fits(groups[i:], shape) {
					out = append(out, strings.Join(groups[i:i+len(shape)], ""))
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

func isCard(s string) bool {
	for _, d := range numbers(s, []int{4, 4, 4, 4}, []int{4, 6, 5}, []int{4, 6, 4}, []int{16}, []int{15}, []int{14}) {
		ok := len(d) == 16 && strings.ContainsRune("23456", rune(d[0])) ||
			len(d) == 15 && (strings.HasPrefix(d, "34") || strings.HasPrefix(d, "37")) ||
			len(d) == 14 && (strings.HasPrefix(d, "30") || strings.HasPrefix(d, "36") || strings.HasPrefix(d, "38"))
		if ok && luhn(d) {
			return true
		}
	}
	return false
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

// isMyNumberは、12桁のうち検査用の数字まで合うものだけを見る。
func isMyNumber(s string) bool {
	for _, d := range numbers(s, []int{4, 4, 4}, []int{12}) {
		if len(d) != 12 {
			continue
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
		if check == int(d[11]-'0') {
			return true
		}
	}
	return false
}

func isSecret(s string) bool {
	return tokenPattern.MatchString(s) || assigned.MatchString(s) || urlUser.MatchString(s) || urlSecret.MatchString(s)
}

// secretStartは、合言葉のうち最初のものの始まりを返す。なければ-1。
func secretStart(s string) int {
	first := -1
	for _, p := range []*regexp.Regexp{tokenPattern, assigned, urlUser, urlSecret} {
		m := p.FindStringSubmatchIndex(s)
		if m == nil {
			continue
		}
		at := m[0]
		if len(m) > 2 && m[2] >= 0 {
			at = m[2] // 前の字を含めない
		}
		if first < 0 || at < first {
			first = at
		}
	}
	return first
}

// 説明書に広く載っている名前は、調べものに使うので止めない。
var publicHosts = []string{"metadata.google.internal", "host.docker.internal", "gateway.docker.internal", "svc.cluster.local", "cluster.local", "localhost.localdomain", "raspberrypi.local"}

func isInternal(s string) bool {
	for _, a := range address.FindAllString(s, -1) {
		ip, e := netip.ParseAddr(a)
		if e != nil || !ip.IsPrivate() {
			continue
		}
		b := ip.As4()
		// ルーターの初期値や網の表記として広く使われるものは止めない。
		if b[3] != 0 && b[3] != 1 && b[3] != 254 && b[3] != 255 {
			return true
		}
	}
	for {
		m := internalHost.FindStringSubmatchIndex(s)
		if m == nil {
			return false
		}
		if host := s[m[2]:m[3]]; !slices.Contains(publicHosts, host) && !strings.HasSuffix(host, ".svc.cluster.local") {
			return true
		}
		s = s[m[3]:] // 後ろの区切りは、次の名前の前の区切りでもあるので残す
	}
}

var publicUsers = []string{"user", "username", "users", "you", "yourname", "your-name", "me", "root", "runner", "ubuntu", "pi", "public", "default", "linuxbrew", "node", "shared", "name", "env",
	"all users", "default user", "user name", "your name", "ゆーざー", "ゆーざ", "ゆーざー名", "ゆーざ名", "利用者名", "名前"} // foldで変えた後の形

func isUserPath(s string) bool { return userPathStart(s) >= 0 }

// userPathStartは、利用者名を含む場所のうち、最初のものの始まりを返す。なければ-1。
func userPathStart(s string) int {
	for from := 0; ; {
		m := homes.FindStringSubmatchIndex(s[from:])
		if m == nil {
			return -1
		}
		end := from + m[1]
		if name := userName(s[end:], s[from+m[2]:from+m[3]] == "home"); name != "" && !slices.Contains(publicUsers, name) {
			return from + m[0]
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
