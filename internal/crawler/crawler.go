// Package crawlerは、指定したサイトを1ページずつ巡回し、投入用のレコードを作る。
// 索引には触れない。本文は保存しない。
package crawler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/classifier"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/urlnorm"
)

const (
	maxPageBytes        = 2 << 20
	maxRobotsBytes      = 500 << 10
	maxSitemapBytes     = 10 << 20
	maxTextBytes        = 2000
	maxDescriptionBytes = 1024
	maxURLBytes         = config.MaxURLBytes
	maxRedirects        = 5
	maxSitemaps         = 10
	maxLimit            = 100000
	maxQueue            = 200000
	maxDelay            = time.Hour
	maxFailures         = 5 // 続けて取得に失敗したら、そのサイトをやめる
	maxClassifyFailures = 3
	fetchTimeout        = 20 * time.Second
)

// Reportは1サイトの結果。Skippedは、書き出さなかった理由ごとのページ数。
type Report struct {
	Start   string         `json:"start"`
	Fetched int            `json:"fetched"`
	Records int            `json:"records"`
	Skipped map[string]int `json:"skipped"`
	Error   string         `json:"error,omitempty"`
}

type Crawler struct {
	config     Config
	client     *http.Client
	classifier classifier.Classifier
	wait       func(context.Context, time.Duration) error

	mu       sync.Mutex // 以下と、レコードの書き出しを守る
	failures int        // 続けて分類に失敗した回数
}

func New(c Config, cl classifier.Classifier) *Crawler {
	dialer := &net.Dialer{Timeout: fetchTimeout}
	if !c.AllowPrivate {
		// 名前を解決した後のアドレスで確かめる。
		dialer.Control = func(_, address string, _ syscall.RawConn) error { return publicAddress(address) }
	}
	return &Crawler{config: c, classifier: cl, wait: sleep, client: &http.Client{
		Timeout: fetchTimeout,
		// 転送先もrobots.txtとサイトの範囲を確かめるため、自動では追わない。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: fetchTimeout, ResponseHeaderTimeout: fetchTimeout, MaxResponseHeaderBytes: 64 << 10, IdleConnTimeout: time.Minute, ForceAttemptHTTP2: true},
	}}
}

var errPrivate = errors.New("公開されていないアドレスです（allow_privateで許可できます）")

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
}

func publicAddress(address string) error {
	a, e := netip.ParseAddrPort(address)
	if e != nil {
		return e
	}
	ip := a.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return errPrivate
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return errPrivate
		}
	}
	return nil
}

// Runは全サイトを順に巡回し、レコードをwriteに渡す。サイトの失敗は報告に残して次へ進む。
// 分類サービスが使えないときと、writeの失敗、取り消しでは、全体を止める。
func (c *Crawler) Run(ctx context.Context, write func(record.Record) error) ([]Report, error) {
	var reports []Report
	for _, s := range c.config.Sites {
		v := &visit{Crawler: c, site: s, delay: s.Delay, write: write, done: map[string]bool{}, report: Report{Start: s.Start, Skipped: map[string]int{}}}
		e := v.run(ctx)
		if e != nil {
			v.report.Error = e.Error()
		}
		reports = append(reports, v.report)
		var stop stopError
		if errors.As(e, &stop) || ctx.Err() != nil {
			return reports, e
		}
	}
	return reports, nil
}

// stopErrorは、残りのサイトも続けられない失敗。
type stopError struct{ error }

func (e stopError) Unwrap() error { return e.error }

type visit struct {
	*Crawler
	site   Site
	delay  time.Duration
	last   time.Time
	robots *robots
	write  func(record.Record) error
	failed int    // 続けて取得に失敗した回数
	moved  string // 最後に見つけた、サイトの外への転送先
	report Report
	done   map[string]bool // 書き出したページの正規のURL
	web    bool            // Web全体の巡回。有害なページを書き出さない
}

type response struct {
	status int
	header http.Header
	body   []byte
}

// getは、前の取得からdelay以上あけて1回だけ取得する。
func (v *visit) get(ctx context.Context, target string, limit int64) (response, error) {
	if !v.last.IsZero() {
		if e := v.wait(ctx, time.Until(v.last.Add(v.delay))); e != nil {
			return response{}, e
		}
	}
	defer func() { v.last = time.Now() }()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if e != nil {
		return response{}, e
	}
	req.Header.Set("User-Agent", v.config.Agent)
	req.Header.Set("Accept", "text/html, application/xhtml+xml, application/xml;q=0.8, text/plain;q=0.5")
	res, e := v.client.Do(req)
	if e != nil {
		return response{}, e
	}
	defer res.Body.Close()
	r := response{status: res.StatusCode, header: res.Header}
	if res.StatusCode == http.StatusOK {
		r.body, e = io.ReadAll(io.LimitReader(res.Body, limit+1))
	}
	return r, e
}

func origin(target string) string {
	u, e := url.Parse(target)
	if e != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (v *visit) inside(target string) bool {
	return target != "" && origin(target) == origin(v.site.Start)
}

func (v *visit) loadRobots(ctx context.Context) error {
	target := origin(v.site.Start) + "/robots.txt"
	for range maxRedirects + 1 {
		r, e := v.get(ctx, target, maxRobotsBytes)
		if e != nil {
			return fmt.Errorf("robots.txtを確認できないため中止しました: %w", e)
		}
		switch {
		case r.status >= 300 && r.status < 400 && r.header.Get("Location") != "":
			if target = absolute(target, r.header.Get("Location")); target != "" {
				continue
			}
		case r.status == http.StatusOK:
			v.robots = parseRobots(string(r.body[:min(len(r.body), maxRobotsBytes)]), v.config.Agent)
			if v.robots.delay > maxDelay.Seconds() {
				return fmt.Errorf("robots.txtのCrawl-delayが長すぎるため中止しました: %v秒", v.robots.delay)
			}
			v.delay = max(v.delay, time.Duration(v.robots.delay*float64(time.Second)))
			return nil
		case r.status >= 400 && r.status < 500 && r.status != http.StatusTooManyRequests:
			v.robots = &robots{} // robots.txtがないサイト
			return nil
		}
		return fmt.Errorf("robots.txtを確認できないため中止しました（HTTP %d）", r.status)
	}
	return fmt.Errorf("robots.txtの転送が多すぎるため中止しました")
}

func (v *visit) allowed(target string) bool {
	u, e := url.Parse(target)
	return e == nil && v.robots.allowed(u.RequestURI())
}

var errBusy = errors.New("相手のサーバーが混雑を知らせたため中止しました")

func busy(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable
}

func (v *visit) run(ctx context.Context) error {
	if e := v.loadRobots(ctx); e != nil {
		return e
	}
	queue, seen := []string{}, map[string]bool{}
	add := func(target string) {
		if v.inside(target) && !seen[target] && len(seen) < maxQueue {
			seen[target] = true
			queue = append(queue, target)
		}
	}
	add(v.site.Start)
	if v.site.Limit > 1 {
		if e := v.sitemaps(ctx, add); e != nil {
			return e
		}
	}
	for len(queue) > 0 && v.report.Fetched < v.site.Limit {
		target := queue[0]
		queue = queue[1:]
		links, e := v.page(ctx, target)
		if e != nil {
			return e
		}
		for _, link := range links {
			add(link)
		}
	}
	return nil
}

// pageは1ページを取得して書き出し、次にたどるURLを返す。エラーは、このサイトをやめるときだけ返す。
func (v *visit) page(ctx context.Context, target string) ([]string, error) {
	skip := func(reason string) ([]string, error) { v.report.Skipped[reason]++; return nil, nil }
	if !v.allowed(target) {
		return skip("robots")
	}
	r, e := v.get(ctx, target, maxPageBytes)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	v.report.Fetched++
	if e != nil {
		if v.failed++; v.failed >= maxFailures || errors.Is(e, errPrivate) {
			return nil, fmt.Errorf("取得に続けて失敗したため中止しました: %w", e)
		}
		return skip("fetch_error")
	}
	v.failed = 0
	if busy(r.status) {
		return nil, fmt.Errorf("%w（HTTP %d）", errBusy, r.status)
	}
	if location := r.header.Get("Location"); r.status >= 300 && r.status < 400 && location != "" {
		next := absolute(target, location)
		if v.inside(next) {
			skip("redirect")
		} else {
			skip("redirect_outside")
			v.moved = next
		}
		return []string{next}, nil
	}
	kind, _, _ := strings.Cut(r.header.Get("Content-Type"), ";")
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch {
	case r.status != http.StatusOK:
		return skip(fmt.Sprintf("http_%d", r.status))
	case kind != "text/html" && kind != "application/xhtml+xml":
		return skip("not_html")
	case len(r.body) > maxPageBytes:
		return skip("too_large")
	}
	p, e := parsePage(r.body, r.header.Get("Content-Type"))
	if e != nil {
		return skip("invalid")
	}
	for _, h := range r.header.Values("X-Robots-Tag") {
		addDirectives(p.directives, h)
	}
	base := target
	if b := absolute(target, p.base); p.base != "" && b != "" {
		base = b
	}
	var links []string
	if !p.directives["nofollow"] {
		for _, link := range p.links {
			if link = absolute(base, link); link != "" {
				links = append(links, link)
			}
		}
	}
	if p.directives["noindex"] {
		skip("noindex")
		return links, nil
	}
	return links, v.save(ctx, target, base, p)
}

func (v *visit) save(ctx context.Context, target, base string, p page) error {
	rec := record.Record{URL: target, Title: clip(p.title, config.MaxTitleBytes), FetchedAt: time.Now().UTC().Truncate(time.Second)}
	description := clip(p.description, maxDescriptionBytes)
	if v.site.Description {
		rec.Description = description
	}
	if canonical := absolute(base, p.canonical); p.canonical != "" && v.inside(canonical) {
		rec.CanonicalURL = canonical
	}
	rec.Lang = p.lang
	if rec.Validate() != nil {
		rec.Lang = "" // langの誤りだけなら、ページは残す。
	}
	if rec.Validate() != nil {
		v.report.Skipped["invalid"]++
		return nil
	}
	key := rec.CanonicalURL
	if key == "" {
		key = rec.URL
	}
	if key, _ = urlnorm.Normalize(key); v.done[key] {
		v.report.Skipped["duplicate"]++
		return nil
	}
	if v.web && siteNameOnly(target, rec.Title) {
		v.report.Skipped["useless"]++
		return nil
	}
	result, e := v.classifier.Classify(ctx, classifier.Input{URL: target, Title: rec.Title, Description: description, Text: clip(p.text, maxTextBytes)})
	v.mu.Lock()
	defer v.mu.Unlock()
	if e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var fatal classifier.FatalError
		if v.failures++; errors.As(e, &fatal) || v.failures >= maxClassifyFailures {
			return stopError{fmt.Errorf("分類に失敗したため中止しました: %w", e)}
		}
		// 分類なしで書き出すと、前回の分類を消してしまう。
		v.report.Skipped["classify_error"]++
		return nil
	}
	v.failures = 0
	if v.web && result.Harmful {
		v.report.Skipped["harmful"]++
		return nil
	}
	if v.web && result.Useless {
		v.report.Skipped["useless"]++
		return nil
	}
	rec.Classifier = result.Classifier
	fixed := map[string]bool{}
	for _, path := range v.site.Categories {
		if !fixed[path] {
			fixed[path] = true
			rec.Categories = append(rec.Categories, record.Category{Path: path, Probability: 1})
		}
	}
	for _, category := range result.Categories {
		if !fixed[category.Path] {
			rec.Categories = append(rec.Categories, category)
		}
	}
	if e := v.write(rec); e != nil {
		return stopError{e}
	}
	v.done[key] = true
	v.report.Records++
	return nil
}

// sitemapsは、robots.txtに書かれたサイトマップ（なければ/sitemap.xml）からURLを集める。
// 読めないサイトマップは無視し、ページ内のリンクで続ける。
func (v *visit) sitemaps(ctx context.Context, add func(string)) error {
	root := origin(v.site.Start) + "/"
	queue, seen := []string{}, map[string]bool{}
	push := func(link string) {
		if target := absolute(root, link); v.inside(target) && !seen[target] {
			seen[target] = true
			queue = append(queue, target)
		}
	}
	for _, s := range v.robots.sitemaps {
		push(s)
	}
	if len(v.robots.sitemaps) == 0 {
		push("/sitemap.xml")
	}
	for n := 0; len(queue) > 0 && n < maxSitemaps; n++ {
		target := queue[0]
		queue = queue[1:]
		if !v.allowed(target) {
			continue
		}
		r, e := v.get(ctx, target, maxSitemapBytes)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e == nil && busy(r.status) {
			return fmt.Errorf("%w（HTTP %d）", errBusy, r.status)
		}
		if e != nil || r.status != http.StatusOK || len(r.body) > maxSitemapBytes {
			continue
		}
		// 途中で壊れていても、読めたところまでは使う。
		pages, nested, _ := parseSitemap(r.body)
		for _, p := range pages {
			add(absolute(root, p))
		}
		for _, s := range nested {
			push(s)
		}
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
