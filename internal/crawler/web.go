package crawler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/net/idna"

	"github.com/chinng-inta/flooding-web-search/internal/record"
)

// Webは、入口からリンクをたどり、サイトをまたいで広げる巡回の設定。
type Web struct {
	Seeds []string `yaml:"seeds"`
	// Wikipediaは、入口を得る言語版の符号。無作為に選ばれた記事の外部リンクを入口にする。
	Wikipedia []string `yaml:"wikipedia"`
	Limit     int      `yaml:"limit"`    // 1回の実行で取得するページ数
	PerHost   int      `yaml:"per_host"` // 1回の実行で、1つのドメインから取得するページ数
	MaxHost   int      `yaml:"max_host"` // 通算で、1つのホストから取得するページ数
	Workers   int      `yaml:"workers"`  // 同時に回るホストの数
	// Delayは、同じホストの取得の間隔。
	Delay   time.Duration `yaml:"delay"`
	State   string        `yaml:"state"`
	Exclude []string      `yaml:"exclude"` // 取得しないドメイン
}

func (w *Web) prepare() error {
	for i, s := range w.Seeds {
		if w.Seeds[i] = absolute(s, ""); w.Seeds[i] == "" {
			return fmt.Errorf("web.seedsはhttpかhttpsのURLにしてください: %q", s)
		}
	}
	if len(w.Seeds) == 0 && len(w.Wikipedia) == 0 {
		return fmt.Errorf("webには、seedsかwikipediaが必要です")
	}
	if w.State == "" {
		return fmt.Errorf("web.stateに、巡回の記録を置くファイルを書いてください")
	}
	for _, d := range []struct {
		value    *int
		def, max int
		name     string
	}{{&w.Limit, 200, maxLimit, "limit"}, {&w.PerHost, 5, 1000, "per_host"}, {&w.MaxHost, 200, maxLimit, "max_host"}, {&w.Workers, 4, 32, "workers"}} {
		if *d.value == 0 {
			*d.value = d.def
		}
		if *d.value < 1 || *d.value > d.max {
			return fmt.Errorf("web.%sは1〜%dです", d.name, d.max)
		}
	}
	if w.Delay == 0 {
		w.Delay = 5 * time.Second
	}
	if w.Delay < time.Second || w.Delay > maxDelay {
		return fmt.Errorf("web.delayは1s〜%vです", maxDelay)
	}
	for i, d := range w.Exclude {
		// 集めるURLの名前と同じ形にそろえる。違う形のままだと、除外が効かない。
		name, e := strings.Trim(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), "*."), "."), error(nil)
		if strings.ContainsFunc(name, func(r rune) bool { return r > 127 }) {
			name, e = idna.Lookup.ToASCII(name)
		}
		if w.Exclude[i] = name; e != nil || name == "" || strings.ContainsAny(name, "/:*") {
			return fmt.Errorf("web.excludeには、ドメイン名だけを書いてください: %q", d)
		}
	}
	for _, l := range w.Wikipedia {
		if !wikipediaLanguage.MatchString(l) {
			return fmt.Errorf("web.wikipediaには、jaやenのような言語版の符号を書いてください: %q", l)
		}
	}
	return nil
}

// WebReportは、Web全体の巡回の結果。
type WebReport struct {
	Hosts     int            `json:"hosts"` // 回ったホストの数
	Fetched   int            `json:"fetched"`
	Records   int            `json:"records"`
	Skipped   map[string]int `json:"skipped"`
	Failed    int            `json:"failed"` // 途中でやめたホストの数
	Wikipedia string         `json:"wikipedia_error,omitempty"`
}

// RunWebは、記録に残る続きから、上限まで巡回する。同じドメインは1回の実行で1度だけ回る。
func (c *Crawler) RunWeb(ctx context.Context, write func(record.Record) error) (WebReport, error) {
	w, report := *c.config.Web, WebReport{Skipped: map[string]int{}}
	f, e := openFrontier(w.State, w.Exclude, w.MaxHost)
	if e != nil {
		return report, e
	}
	defer f.db.Close()
	if e := f.add("", w.Seeds, map[string]bool{}); e != nil {
		return report, e
	}
	// Wikipediaを使えなくても、記録に残るURLで続ける。
	for i, l := range w.Wikipedia {
		if i > 0 {
			if e := c.wait(ctx, w.Delay); e != nil {
				return report, e
			}
		}
		found, e := c.wikipedia(ctx, l)
		if e != nil {
			report.Wikipedia = e.Error()
			continue
		}
		if e := f.add("", found, map[string]bool{}); e != nil {
			return report, e
		}
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var mu sync.Mutex // 以下とreportを守る
	idle := sync.NewCond(&mu)
	used, active, left := map[string]bool{}, 0, w.Limit
	var ready []string
	// nextは、次のホストと、取得してよいページ数を返す。ほかの作業者がリンクを見つけるかもしれない間は待つ。
	next := func() (string, int) {
		mu.Lock()
		defer mu.Unlock()
		for {
			if ctx.Err() != nil || left <= 0 && active == 0 {
				return "", 0
			}
			if left > 0 && len(ready) == 0 {
				var e error
				if ready, e = f.pick(w.Workers, used); e != nil {
					cancel(e)
					return "", 0
				}
			}
			if left > 0 && len(ready) > 0 {
				o, n := ready[0], min(left, w.PerHost)
				ready, left, active = ready[1:], left-n, active+1
				return o, n
			}
			if active == 0 {
				return "", 0
			}
			idle.Wait()
		}
	}
	var workers sync.WaitGroup
	for range w.Workers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				o, n := next()
				if o == "" {
					idle.Broadcast()
					return
				}
				v, e := c.host(ctx, f, o, n, write)
				// httpからhttpsやwwwへ転送するサイトは多いので、同じドメインの転送先を続けて回る。
				rest := n - v.report.Fetched
				if e == nil && v.moved != "" && rest > 0 && origin(v.moved) != o && domainOf(origin(v.moved)) == domainOf(o) && f.visitable(v.moved) {
					before := v.report
					v, e = c.host(ctx, f, origin(v.moved), rest, write)
					v.report.Fetched += before.Fetched
					v.report.Records += before.Records
					for k, x := range before.Skipped {
						v.report.Skipped[k] += x
					}
				}
				mu.Lock()
				active--
				left += n - v.report.Fetched // 使わなかった分は、ほかのホストに回す
				report.Hosts++
				report.Fetched += v.report.Fetched
				report.Records += v.report.Records
				for k, x := range v.report.Skipped {
					report.Skipped[k] += x
				}
				var stop stopError
				if errors.As(e, &stop) {
					cancel(e)
				} else if e != nil && ctx.Err() == nil {
					report.Failed++
				}
				mu.Unlock()
				idle.Broadcast()
			}
		}()
	}
	workers.Wait()
	return report, context.Cause(ctx)
}

// hostは、1つのホストからnページまで取得し、見つけたリンクを記録に加える。
func (c *Crawler) host(ctx context.Context, f *frontier, o string, n int, write func(record.Record) error) (*visit, error) {
	v := &visit{Crawler: c, web: true, delay: c.config.Web.Delay, site: Site{Start: o + "/", Limit: n}, write: write,
		done: map[string]bool{}, report: Report{Skipped: map[string]int{}}}
	counted := map[string]bool{}
	e := v.loadRobots(ctx)
	// robots.txtで断られたURLばかりのときに、長く回り続けない。
	for tries := 0; e == nil && v.report.Fetched < n && tries < maxHostQueue; tries++ {
		var target string
		if target, e = f.pop(o); e != nil {
			e = stopError{e}
			break
		}
		if target == "" {
			break
		}
		var links []string
		links, e = v.page(ctx, target)
		if x := f.add(o, links, counted); x != nil {
			e = stopError{x}
		}
	}
	if ctx.Err() != nil {
		return v, ctx.Err()
	}
	if x := f.finish(o, e != nil); x != nil {
		return v, stopError{x}
	}
	return v, e
}

var wikipediaLanguage = regexp.MustCompile(`^[a-z]{2,12}(-[a-z]{2,12})*$`)

// wikipediaAPIは、試験で差し替える。
var wikipediaAPI = "https://%s.wikipedia.org/w/api.php"

// wikipediaは、無作為に選ばれた20記事の外部リンクを、公式のAPIへの1回の問い合わせで得る。
func (c *Crawler) wikipedia(ctx context.Context, language string) ([]string, error) {
	fail := func(e error) ([]string, error) {
		return nil, fmt.Errorf("Wikipedia（%s）から入口を得られません: %w", language, e)
	}
	q := url.Values{"action": {"query"}, "format": {"json"}, "formatversion": {"2"}, "maxlag": {"5"},
		"generator": {"random"}, "grnnamespace": {"0"}, "grnlimit": {"20"}, "prop": {"extlinks"}, "ellimit": {"max"}}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(wikipediaAPI, language)+"?"+q.Encode(), nil)
	if e != nil {
		return fail(e)
	}
	req.Header.Set("User-Agent", c.config.Agent)
	res, e := c.client.Do(req)
	if e != nil {
		return fail(e)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("HTTP %d", res.StatusCode))
	}
	var r struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
		Query struct {
			Pages []struct {
				Links []struct {
					URL string `json:"url"`
				} `json:"extlinks"`
			} `json:"pages"`
		} `json:"query"`
	}
	if e := json.NewDecoder(io.LimitReader(res.Body, maxPageBytes)).Decode(&r); e != nil {
		return fail(e)
	}
	if r.Error != nil {
		return fail(errors.New(r.Error.Code))
	}
	var out []string
	for _, p := range r.Query.Pages {
		for _, l := range p.Links {
			if u := absolute(l.URL, ""); u != "" {
				out = append(out, u)
			}
		}
	}
	return out, nil
}

var homePath = regexp.MustCompile(`^/([a-z]{2}(-[a-z]{2})?/?)?(index\.[a-z]+)?$`)

// siteNameOnlyは、トップページ以外なのに、題名がサイトの名前だけで、内容が分からないページかを返す。
func siteNameOnly(target, title string) bool {
	u, e := url.Parse(target)
	if e != nil || u.RawQuery == "" && (u.Path == "" || homePath.MatchString(strings.ToLower(u.Path))) {
		return false
	}
	only := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, s)
	}
	name, host := only(title), strings.TrimPrefix(u.Hostname(), "www.")
	if name == "" || name == only(host) {
		return true
	}
	labels := strings.Split(host, ".")
	for _, l := range labels[:len(labels)-1] {
		if name == only(l) {
			return true
		}
	}
	return false
}
