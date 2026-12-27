// Package urlnorm は索引キー専用のURL正規化を提供する。表示URLには適用しない。
package urlnorm

import (
	"fmt"
	"golang.org/x/net/idna"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

func Normalize(raw string) (string, error) { return normalize(raw, false) }

// CheckWireは、通信で届いた結果のURLを、ワイヤ3.0の公開時と同じ基準で検査する。
// Normalizeの基準を厳しくしても、古い3.0のピアが正しいとみなす結果を、相手の不正に数えないため。
// Normalizeできない結果は、統合のときに1件だけ捨てる。
func CheckWire(raw string) error { _, e := normalize(raw, true); return e }

func ascii(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r > 127 }) < 0
}

// slashesは、ブラウザと同じく、パスの中の\を/とみなす。クエリとフラグメントは変えない。
func slashes(raw string) string {
	start := strings.Index(raw, "://")
	if start < 0 {
		return raw
	}
	start += len("://")
	end := len(raw)
	if i := strings.IndexAny(raw[start:], "?#"); i >= 0 {
		end = start + i
	}
	path := strings.IndexByte(raw[start:end], '/')
	if path < 0 {
		return raw
	}
	path += start
	return raw[:path] + strings.ReplaceAll(raw[path:end], `\`, "/") + raw[end:]
}

// normalizeは、wire30ならワイヤ3.0の公開時の規則を使う。
func normalize(raw string, wire30 bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if !wire30 {
		raw = slashes(raw)
	}
	u, e := url.Parse(raw)
	if e != nil {
		return "", e
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return "", fmt.Errorf("userinfoのないHTTP(S) URLが必要です")
	}
	host := u.Hostname()
	if wire30 {
		host = strings.ToLower(host)
	}
	// 先に小文字にすると、İのように別のドメインのASCII文字へ変わる文字がある。IDNAの対応表に任せる。
	if !ascii(host) {
		host, e = idna.Lookup.ToASCII(host)
		if e != nil || host == "" {
			return "", fmt.Errorf("URLのホスト名が不正です")
		}
	}
	host = strings.ToLower(host)

	host = strings.TrimSuffix(host, ".")
	if address, err := netip.ParseAddr(host); err == nil {
		if address.Zone() != "" {
			return "", fmt.Errorf("URLのzone付きIPは非対応です")
		}
		host = address.Unmap().String()
	} else {
		if host == "" || len(host) > 253 {
			return "", fmt.Errorf("URLのホスト名が不正です")
		}
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return "", fmt.Errorf("URLのホストラベルが不正です")
			}
			for _, c := range label {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
					return "", fmt.Errorf("URLのホスト文字が不正です")
				}
			}
		}
	}
	port := u.Port()
	if port != "" && !wire30 {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil {
			return "", fmt.Errorf("URLのポートが不正です")
		}
		port = strconv.FormatUint(n, 10)
	}
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	path, e := percent(u.EscapedPath())
	if e != nil {
		return "", e
	}
	path = removeDots(path)
	path = strings.TrimRight(path, "/")
	if path == "" {
		path = "/"
	}
	u.Path, e = url.PathUnescape(path)
	if e != nil {
		return "", e
	}
	u.RawPath = path
	u.Fragment = ""
	u.RawFragment = ""
	// セミコロンは値の一部として保持する。値なしflagとflag=も区別する。
	type pair struct{ key, raw string }
	var pairs []pair
	for _, part := range strings.Split(u.RawQuery, "&") {
		if part == "" {
			continue
		}
		key := strings.SplitN(part, "=", 2)[0]
		decoded, e := url.QueryUnescape(key)
		if e != nil {
			return "", e
		}
		if _, e = url.QueryUnescape(part); e != nil {
			return "", e
		}
		lower := strings.ToLower(decoded)
		if strings.HasPrefix(lower, "utm_") || lower == "fbclid" || lower == "gclid" {
			continue
		}
		normalized, e := percent(part)
		if e != nil {
			return "", e
		}
		pairs = append(pairs, pair{decoded, normalized})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = p.raw
	}
	u.RawQuery = strings.Join(parts, "&")
	// 索引の重複排除キーでは、追跡値を除去した後の空queryも裸の?も省略する。
	u.ForceQuery = false
	return u.String(), nil
}
func percent(s string) (string, error) {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	value := func(c byte) int {
		switch {
		case c >= '0' && c <= '9':
			return int(c - '0')
		case c >= 'a' && c <= 'f':
			return int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			return int(c-'A') + 10
		}
		return -1
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			c := s[i]
			if c <= 32 || c >= 127 || strings.ContainsRune(`"<>\^`+"`"+`{}|`, rune(c)) {
				out.WriteByte('%')
				out.WriteByte(hex[c>>4])
				out.WriteByte(hex[c&15])
			} else {
				out.WriteByte(c)
			}
			continue
		}
		if i+2 >= len(s) || value(s[i+1]) < 0 || value(s[i+2]) < 0 {
			return "", fmt.Errorf("URLのpercent escapeが不正です")
		}
		c := byte(value(s[i+1])*16 + value(s[i+2]))
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", rune(c)) {
			out.WriteByte(c)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[c>>4])
			out.WriteByte(hex[c&15])
		}
		i += 2
	}
	return out.String(), nil
}

// RFC 3986 §5.2.4。二重slashやエスケープされたslashは保持する。
func removeDots(in string) string {
	out := ""
	for in != "" {
		switch {
		case strings.HasPrefix(in, "../"):
			in = in[3:]
		case strings.HasPrefix(in, "./"):
			in = in[2:]
		case strings.HasPrefix(in, "/./"):
			in = in[2:]
		case in == "/.":
			in = "/"
		case strings.HasPrefix(in, "/../"):
			in = in[3:]
			if i := strings.LastIndex(out, "/"); i >= 0 {
				out = out[:i]
			} else {
				out = ""
			}
		case in == "/..":
			in = "/"
			if i := strings.LastIndex(out, "/"); i >= 0 {
				out = out[:i]
			} else {
				out = ""
			}
		case in == "." || in == "..":
			in = ""
		default:
			start := 0
			if in[0] == '/' {
				start = 1
			}
			end := strings.IndexByte(in[start:], '/')
			if end < 0 {
				out += in
				in = ""
			} else {
				end += start
				out += in[:end]
				in = in[end:]
			}
		}
	}
	return out
}
