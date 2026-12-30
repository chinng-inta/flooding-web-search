package crawler

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

const urlSafe = "/?:@!$&'()*+,;=-._~[]"

func alnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// escapeは、URLに使えない文字を%で表す。unifyなら、%を使った表記のゆれもそろえる。
func escape(s string, unify bool) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' && i+2 < len(s) {
			if n, e := strconv.ParseUint(s[i+1:i+3], 16, 8); e == nil {
				switch d := byte(n); {
				case !unify:
					b.WriteString(s[i : i+3])
				case alnum(d) || strings.IndexByte("-._~", d) >= 0:
					b.WriteByte(d)
				default:
					b.WriteString(strings.ToUpper(s[i : i+3]))
				}
				i += 2
				continue
			}
		}
		if c == '%' || alnum(c) || strings.IndexByte(urlSafe, c) >= 0 {
			b.WriteByte(c)
		} else {
			b.Write([]byte{'%', hex[c>>4], hex[c&15]})
		}
	}
	return b.String()
}

type rule struct {
	length  int
	allow   bool
	pattern *regexp.Regexp
}

// robotsはrobots.txt（RFC 9309）。最も長く一致した規則に従い、同じ長さなら許可を優先する。
type robots struct {
	rules    []rule
	delay    float64 // 秒
	sitemaps []string
}

var agentToken = regexp.MustCompile(`^[A-Za-z_-]+`)

func parseRobots(text, agent string) *robots {
	type line struct{ key, value string }
	type group struct {
		names []string
		lines []line
	}
	token := strings.ToLower(agentToken.FindString(agent))
	r, groups, open := &robots{}, []*group{}, false
	for raw := range strings.Lines(strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r", "\n")) {
		raw, _, _ = strings.Cut(raw, "#")
		key, value, ok := strings.Cut(raw, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch key {
		case "sitemap":
			r.sitemaps = append(r.sitemaps, value)
		case "user-agent":
			if !open {
				groups, open = append(groups, &group{}), true
			}
			g := groups[len(groups)-1]
			g.names = append(g.names, strings.ToLower(value))
		case "allow", "disallow", "crawl-delay":
			if len(groups) > 0 {
				open = false
				g := groups[len(groups)-1]
				g.lines = append(g.lines, line{key, value})
			}
		}
	}
	for _, name := range []string{token, "*"} {
		found := false
		for _, g := range groups {
			for _, n := range g.names {
				if n != name {
					continue
				}
				found = true
				for _, l := range g.lines {
					if l.key == "crawl-delay" {
						if d, e := strconv.ParseFloat(l.value, 64); e == nil && !math.IsNaN(d) {
							r.delay = max(r.delay, d)
						}
					} else if l.value != "" {
						r.rules = append(r.rules, rule{len(l.value), l.key == "allow", robotsPattern(l.value)})
					}
				}
				break
			}
		}
		if found {
			break
		}
	}
	return r
}

func robotsPattern(value string) *regexp.Regexp {
	value, end := strings.CutSuffix(value, "$")
	parts := strings.Split(value, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(escape(p, true))
	}
	s := `(?s)^` + strings.Join(parts, ".*")
	if end {
		s += "$"
	}
	return regexp.MustCompile(s)
}

// allowedは、パスとクエリ（/から始まる）を取得してよいかを返す。
func (r *robots) allowed(target string) bool {
	target, length, allow := escape(target, true), -1, true
	for _, rule := range r.rules {
		if (rule.length > length || rule.length == length && rule.allow) && rule.pattern.MatchString(target) {
			length, allow = rule.length, rule.allow
		}
	}
	return allow
}
