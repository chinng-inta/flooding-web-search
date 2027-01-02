package webui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/classifier"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/crawler"
	"github.com/chinng-inta/flooding-web-search/internal/crawljob"
	"github.com/chinng-inta/flooding-web-search/internal/settings"
)

// pageSizeは、確認待ちの一覧で1度に見せる件数。
const pageSize = 100

type providerView struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Key    string `json:"key"`
	HasEnv bool   `json:"has_env"`
}

func (s *Server) crawlerState() (map[string]any, error) {
	current, last, next := s.Crawler.Status()
	pending, e := s.Crawler.Pending()
	if e != nil {
		return nil, e
	}
	providers := []providerView{}
	models := classifier.Providers()
	for _, id := range []string{"jev", "openai", "gemini"} {
		providers = append(providers, providerView{id, models[id], s.Crawler.Keys.Source(id), s.Crawler.Keys.HasEnv(id)})
	}
	now := s.Settings.Get().Crawler
	return map[string]any{"settings": now, "revision": revision(now), "running": current, "last": last, "next": stamp(next), "pending": len(pending), "providers": providers, "max_pages": config.MaxCrawlPages}, nil
}

// revisionは、画面が見ている設定の版。古い画面で、ほかで変えた設定を戻さないために使う。
func revision(c settings.Crawler) string {
	raw, _ := json.Marshal(c) // 読み込んだ設定は必ず書き出せる
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *Server) replyCrawler(w http.ResponseWriter) {
	v, e := s.crawlerState()
	if e != nil {
		fail(w, http.StatusInternalServerError, "crawl_failed", e)
		return
	}
	reply(w, v)
}

func crawlError(w http.ResponseWriter, e error) {
	for _, known := range []struct {
		e      error
		status int
		code   string
	}{
		{crawljob.ErrRunning, 409, "crawl_running"}, {crawljob.ErrNotSet, 409, "crawl_not_set"}, {crawljob.ErrPendingFull, 409, "crawl_pending_full"}, {crawljob.ErrForeign, 409, "crawl_foreign"},
		{crawljob.ErrNoKey, 409, "crawl_no_key"}, {crawljob.ErrChanged, 409, "crawl_changed"}, {crawljob.ErrProvider, 400, "crawl_provider"}, {crawljob.ErrKey, 400, "key_invalid"},
	} {
		if errors.Is(e, known.e) {
			fail(w, known.status, known.code, nil)
			return
		}
	}
	fail(w, http.StatusInternalServerError, "crawl_failed", e)
}

func (s *Server) crawlerRoutes(mux *http.ServeMux, edit func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET /api/crawler", func(w http.ResponseWriter, r *http.Request) { s.replyCrawler(w) })
	edit("PUT /api/crawler", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Settings settings.Crawler `json:"settings"`
			Revision string           `json:"revision"`
			Confirm  bool             `json:"confirm"`
		}
		if !read(w, r, &body) {
			return
		}
		ok := s.update(w, r, func(v *settings.Settings) error {
			if revision(v.Crawler) != body.Revision {
				return errStale
			}
			if body.Settings.AutoIngest && s.Settings.Serving(*v) && !body.Confirm && !v.Crawler.AutoIngest {
				return errConfirmAuto
			}
			v.Crawler = body.Settings
			return nil
		}, func(v settings.Settings) { s.Crawler.Changed(v.Crawler) })
		if ok {
			s.Crawler.Reschedule()
			s.replyCrawler(w)
		}
	})
	// importは、手で書いたcrawl.yamlを入力欄に写すだけで、保存はしない。
	edit("POST /api/crawler/import", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			YAML string `json:"yaml"`
		}
		if !read(w, r, &body) {
			return
		}
		c, e := crawler.Parse([]byte(body.YAML))
		if e != nil {
			fail(w, http.StatusBadRequest, "import_invalid", e)
			return
		}
		out := settings.Crawler{Agent: c.Agent, Provider: c.Classifier.Provider, Model: c.Classifier.Model, Threshold: c.Classifier.Threshold}
		if c.Web != nil {
			out.Mode, out.Seeds, out.Wikipedia, out.Exclude, out.Limit = settings.CrawlWeb, c.Web.Seeds, c.Web.Wikipedia, c.Web.Exclude, c.Web.Limit
		} else {
			// 画面の上限は、すべてのサイトに同じ数を使う。どのサイトでも書かれた数を超えないよう、最も小さい数にする。
			out.Mode, out.Limit = settings.CrawlSites, c.Sites[0].Limit
			for _, site := range c.Sites {
				out.Seeds, out.Limit = append(out.Seeds, site.Start), min(out.Limit, site.Limit)
			}
		}
		out.Limit = min(out.Limit, config.MaxCrawlPages)
		lowered := c.Web != nil && c.Web.Limit != out.Limit || slices.ContainsFunc(c.Sites, func(x crawler.Site) bool { return x.Limit != out.Limit })
		reply(w, map[string]any{"settings": out, "limit_lowered": lowered})
	})
	edit("POST /api/crawler/run", func(w http.ResponseWriter, r *http.Request) {
		if e := s.Crawler.Start(s.Context, false); e != nil {
			crawlError(w, e)
			return
		}
		s.replyCrawler(w)
	})
	edit("POST /api/crawler/stop", func(w http.ResponseWriter, r *http.Request) {
		s.Crawler.Stop()
		s.replyCrawler(w)
	})
	mux.HandleFunc("GET /api/crawler/pending", func(w http.ResponseWriter, r *http.Request) {
		pending, e := s.Crawler.Pending()
		if e != nil {
			crawlError(w, e)
			return
		}
		type item struct {
			Key         string   `json:"key"`
			URL         string   `json:"url"`
			Title       string   `json:"title"`
			Description string   `json:"description,omitempty"`
			Lang        string   `json:"lang,omitempty"`
			Categories  []string `json:"categories,omitempty"`
		}
		items := []item{}
		for _, v := range pending[:min(len(pending), pageSize)] {
			x := item{Key: crawljob.Version(v), URL: v.URL, Title: v.Title, Description: v.Description, Lang: v.Lang}
			for _, c := range v.Categories {
				x.Categories = append(x.Categories, c.Path)
			}
			items = append(items, x)
		}
		reply(w, map[string]any{"total": len(pending), "items": items})
	})
	edit("POST /api/crawler/pending", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Approve []string `json:"approve"`
			Discard []string `json:"discard"`
			// Publicは、加えると誰の検索にも出ることを、画面が見せていたか。
			Public bool `json:"public"`
		}
		if !read(w, r, &body) {
			return
		}
		if len(body.Approve) > 0 && s.Node.Serving() && !body.Public {
			fail(w, http.StatusConflict, "crawl_public", nil)
			return
		}
		added, excluded, e := s.Crawler.Resolve(r.Context(), body.Approve, body.Discard)
		if e != nil {
			crawlError(w, e)
			return
		}
		reply(w, map[string]int{"added": added, "excluded": excluded})
	})

	edit("PUT /api/keys/{provider}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Key string `json:"key"`
		}
		if !read(w, r, &body) {
			return
		}
		if e := s.Crawler.Keys.Set(r.PathValue("provider"), body.Key); e != nil {
			crawlError(w, e)
			return
		}
		s.replyCrawler(w)
	})
	edit("DELETE /api/keys/{provider}", func(w http.ResponseWriter, r *http.Request) {
		if e := s.Crawler.Keys.Delete(r.PathValue("provider")); e != nil {
			crawlError(w, e)
			return
		}
		s.replyCrawler(w)
	})
	edit("POST /api/keys/{provider}/test", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		if !read(w, r, &body) {
			return
		}
		provider := r.PathValue("provider")
		c := crawler.Config{Classifier: classifier.Config{Provider: provider, Model: body.Model, APIKeyFile: s.Crawler.Keys.Path(provider)}}
		if s.Crawler.Keys.Source(provider) == crawljob.KeyNone {
			crawlError(w, crawljob.ErrNoKey)
			return
		}
		cl, e := c.NewClassifier()
		if e != nil {
			fail(w, http.StatusBadRequest, "key_failed", e)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		got, e := cl.Classify(ctx, classifier.Input{URL: "https://www.example.com/", Title: "How to bake bread at home", Text: "A short recipe for a simple loaf of bread."})
		if e != nil {
			fail(w, http.StatusBadGateway, "key_failed", e)
			return
		}
		reply(w, map[string]string{"model": got.Classifier.Model})
	})
}
