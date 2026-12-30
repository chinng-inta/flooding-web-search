package crawler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/taxonomy"
)

// Webは、入口からリンクをたどり、サイトをまたいで広げる巡回の設定。
type Web struct {
	Seeds   []string `yaml:"seeds"`
	Search  *Search  `yaml:"search"`
	Limit   int      `yaml:"limit"`    // 1回の実行で取得するページ数
	PerHost int      `yaml:"per_host"` // 1回の実行で、1つのドメインから取得するページ数
	MaxHost int      `yaml:"max_host"` // 通算で、1つのホストから取得するページ数
	Workers int      `yaml:"workers"`  // 同時に回るホストの数
	// Delayは、同じホストの取得の間隔。
	Delay   time.Duration `yaml:"delay"`
	State   string        `yaml:"state"`
	Exclude []string      `yaml:"exclude"` // 取得しないドメイン
}

// Searchは、入口になるページを探す検索エンジン（SearXNGと互換のJSON API）の設定。
type Search struct {
	URL     string   `yaml:"url"`
	Engines string   `yaml:"engines"`
	Queries []string `yaml:"queries"` // 省略すると、分類の一覧の説明を使う
	PerRun  int      `yaml:"per_run"` // 1回の実行で検索する回数
}

func (w *Web) prepare() error {
	for i, s := range w.Seeds {
		if w.Seeds[i] = absolute(s, ""); w.Seeds[i] == "" {
			return fmt.Errorf("web.seedsはhttpかhttpsのURLにしてください: %q", s)
		}
	}
	if len(w.Seeds) == 0 && w.Search == nil {
		return fmt.Errorf("webには、seedsかsearchが必要です")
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
		if w.Exclude[i] = strings.Trim(strings.ToLower(d), "."); w.Exclude[i] == "" || strings.ContainsAny(d, "/:") {
			return fmt.Errorf("web.excludeには、ドメイン名だけを書いてください: %q", d)
		}
	}
	if s := w.Search; s != nil {
		if s.URL = absolute(s.URL, ""); s.URL == "" {
			return fmt.Errorf("web.search.urlはhttpかhttpsのURLにしてください")
		}
		if s.PerRun == 0 {
			s.PerRun = 3
		}
		if s.PerRun < 1 || s.PerRun > 100 {
			return fmt.Errorf("web.search.per_runは1〜100です")
		}
		if len(s.Queries) == 0 {
			t := taxonomy.Load()
			for _, path := range t.Paths() {
				s.Queries = append(s.Queries, t.Categories[path])
			}
		}
	}
	return nil
}

// WebReportは、Web全体の巡回の結果。
type WebReport struct {
	Hosts   int            `json:"hosts"` // 回ったホストの数
	Fetched int            `json:"fetched"`
	Records int            `json:"records"`
	Skipped map[string]int `json:"skipped"`
	Failed  int            `json:"failed"` // 途中でやめたホストの数
	Search  string         `json:"search_error,omitempty"`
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
	if w.Search != nil {
		// 検索エンジンが使えなくても、記録に残るURLで続ける。
		found, e := c.search(ctx, f, *w.Search)
		if e != nil {
			report.Search = e.Error()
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

// searchは、検索語を順に使い、結果のURLを集める。検索語をひと回りしたら、次のページを調べる。
func (c *Crawler) search(ctx context.Context, f *frontier, s Search) ([]string, error) {
	start, e := f.cursor(s.PerRun)
	if e != nil {
		return nil, e
	}
	// 検索エンジンは利用者が指定した相手なので、家庭内のアドレスでも接続する。
	client := &http.Client{Timeout: 30 * time.Second}
	var out []string
	for i := range s.PerRun {
		if i > 0 {
			if e := c.wait(ctx, c.config.Web.Delay); e != nil {
				return out, e
			}
		}
		n := start + i
		q := url.Values{"format": {"json"}, "q": {s.Queries[n%len(s.Queries)]}, "pageno": {fmt.Sprint(n/len(s.Queries)%10 + 1)}}
		if s.Engines != "" {
			q.Set("engines", s.Engines)
		}
		found, e := query(ctx, client, strings.TrimRight(s.URL, "/")+"/search?"+q.Encode())
		if e != nil {
			return out, fmt.Errorf("検索エンジンを使えません: %w", e)
		}
		out = append(out, found...)
	}
	return out, nil
}

func query(ctx context.Context, client *http.Client, target string) ([]string, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if e != nil {
		return nil, e
	}
	res, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	var r struct {
		Results []struct {
			URL string `json:"url"`
		} `json:"results"`
	}
	if e := json.NewDecoder(io.LimitReader(res.Body, maxPageBytes)).Decode(&r); e != nil {
		return nil, e
	}
	var out []string
	for _, x := range r.Results {
		if u := absolute(x.URL, ""); u != "" {
			out = append(out, u)
		}
	}
	return out, nil
}
