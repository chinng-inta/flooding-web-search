package crawler

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"io"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
	"golang.org/x/net/idna"
)

type page struct {
	title, description, lang, canonical, base, text string
	links                                           []string
	directives                                      map[string]bool
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' })
}

func addDirectives(m map[string]bool, value string) {
	for _, d := range words(value) {
		m[d] = true
		if d == "none" {
			m["noindex"], m["nofollow"] = true, true
		}
	}
}

// clipは空白をまとめ、limitバイト以下にする。
func clip(s string, limit int) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return strings.TrimSpace(s[:limit])
}

// parsePageは、索引と巡回に使う項目だけを取り出す。本文は冒頭だけを、分類のために読む。
func parsePage(body []byte, contentType string) (page, error) {
	p := page{directives: map[string]bool{}}
	r, e := charset.NewReader(bytes.NewReader(body), contentType)
	if e != nil {
		return p, e
	}
	var title, text strings.Builder
	z, inTitle, titleDone, hidden := html.NewTokenizer(r), false, false, atom.Atom(0)
	for {
		switch z.Next() {
		case html.ErrorToken:
			if e := z.Err(); e != io.EOF {
				return p, e
			}
			p.title, p.text = title.String(), text.String()
			return p, nil
		case html.TextToken:
			if inTitle {
				title.Write(z.Text())
			} else if hidden == 0 && text.Len() < maxTextBytes {
				text.Write(z.Text())
				text.WriteByte(' ')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch a := atom.Lookup(name); a {
			case atom.Title:
				if inTitle {
					inTitle, titleDone = false, true
				}
			case hidden:
				hidden = 0
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			get := func(key string) string {
				for _, a := range t.Attr {
					if a.Key == key {
						return strings.TrimSpace(a.Val)
					}
				}
				return ""
			}
			switch t.DataAtom {
			case atom.Html:
				p.lang = get("lang")
			case atom.Title:
				inTitle = !titleDone && t.Type == html.StartTagToken
			case atom.Script, atom.Style, atom.Noscript, atom.Template:
				if hidden == 0 && t.Type == html.StartTagToken {
					hidden = t.DataAtom
				}
			case atom.Base:
				if p.base == "" {
					p.base = get("href")
				}
			case atom.Meta:
				switch strings.ToLower(get("name")) {
				case "description":
					if p.description == "" {
						p.description = get("content")
					}
				case "robots":
					addDirectives(p.directives, get("content"))
				}
			case atom.Link:
				if p.canonical == "" && contains(words(get("rel")), "canonical") {
					p.canonical = get("href")
				}
			case atom.A:
				if href := get("href"); href != "" && !contains(words(get("rel")), "nofollow") {
					p.links = append(p.links, href)
				}
			}
		}
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// absoluteは、リンクを取得できるURLにする。対象外なら空を返す。
func absolute(base, link string) string {
	b, e := url.Parse(base)
	if e != nil {
		return ""
	}
	u, e := b.Parse(strings.TrimSpace(link))
	if e != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.IndexFunc(host, func(r rune) bool { return r > 127 }) >= 0 {
		if host, e = idna.Lookup.ToASCII(host); e != nil {
			return ""
		}
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && !(u.Scheme == "http" && p == "80") && !(u.Scheme == "https" && p == "443") {
		host += ":" + p
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	out := u.Scheme + "://" + host + escape(path, false)
	if u.RawQuery != "" {
		out += "?" + escape(u.RawQuery, false)
	}
	if len(out) > maxURLBytes {
		return ""
	}
	return out
}

// parseSitemapは、ページのURLと、入れ子のサイトマップのURLを返す。
func parseSitemap(body []byte) (pages, nested []string, e error) {
	if bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
		z, e := gzip.NewReader(bytes.NewReader(body))
		if e != nil {
			return nil, nil, e
		}
		if body, e = io.ReadAll(io.LimitReader(z, maxSitemapBytes)); e != nil {
			return nil, nil, e
		}
	}
	type entry struct {
		Loc string `xml:"loc"`
	}
	d := xml.NewDecoder(bytes.NewReader(body))
	d.CharsetReader = charset.NewReaderLabel
	for {
		t, e := d.Token()
		if e == io.EOF {
			return pages, nested, nil
		}
		if e != nil {
			return pages, nested, e
		}
		s, ok := t.(xml.StartElement)
		if !ok || s.Name.Local != "url" && s.Name.Local != "sitemap" {
			continue
		}
		var v entry
		if e := d.DecodeElement(&v, &s); e != nil {
			return pages, nested, e
		}
		if s.Name.Local == "url" {
			pages = append(pages, v.Loc)
		} else {
			nested = append(nested, v.Loc)
		}
	}
}
