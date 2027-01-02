package settings

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // 時間帯の一覧がないコンテナでも、利用者の時刻で動かす

	"github.com/chinng-inta/flooding-web-search/internal/classifier"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/crawler"
)

const (
	CrawlSites = "sites"
	CrawlWeb   = "web"
)

// Crawlerは画面で決める巡回。間隔などの細部は、fws crawlの既定値を使う。
type Crawler struct {
	Scheduled bool     `json:"scheduled,omitempty"`
	DailyAt   string   `json:"daily_at,omitempty"`  // "04:00"の形
	TimeZone  string   `json:"time_zone,omitempty"` // "Asia/Tokyo"の形
	Mode      string   `json:"mode,omitempty"`
	Agent     string   `json:"agent,omitempty"`
	Seeds     []string `json:"seeds,omitempty"`
	Wikipedia []string `json:"wikipedia,omitempty"`
	Limit     int      `json:"limit,omitempty"`
	Exclude   []string `json:"exclude,omitempty"`
	// AutoIngestは、確認を待たずに索引へ入れる。
	AutoIngest bool    `json:"auto_ingest,omitempty"`
	Provider   string  `json:"provider,omitempty"`
	Model      string  `json:"model,omitempty"`
	Threshold  float64 `json:"threshold,omitempty"`
}

func (c Crawler) clone() Crawler {
	c.Seeds, c.Wikipedia, c.Exclude = slices.Clone(c.Seeds), slices.Clone(c.Wikipedia), slices.Clone(c.Exclude)
	return c
}

// Configuredは、巡回を始められるだけの内容があるかを返す。
func (c Crawler) Configured() bool { return c.Mode != "" }

func (c Crawler) check() error {
	if !c.Configured() {
		if c.Scheduled {
			return errors.New("定期的に集めるには、集め方を先に決めてください")
		}
		return nil
	}
	if len(c.Seeds) > config.MaxCrawlSeeds || len(c.Exclude) > config.MaxCrawlSeeds || len(c.Wikipedia) > config.MaxCrawlWikipedia {
		return fmt.Errorf("入口と除外するドメインは%d件、Wikipediaの言語は%d件までです", config.MaxCrawlSeeds, config.MaxCrawlWikipedia)
	}
	if c.Limit < 1 || c.Limit > config.MaxCrawlPages {
		return fmt.Errorf("集めるページ数は1〜%dです", config.MaxCrawlPages)
	}
	if c.Provider != "" && c.Provider != "none" && classifier.KeyEnv(c.Provider) == "" {
		return errors.New("分類サービスの指定が不正です")
	}
	if !(c.Threshold >= 0 && c.Threshold <= 1) || len(c.Model) > 100 || strings.ContainsFunc(c.Model, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return errors.New("分類のモデル名か、確率の下限が不正です")
	}
	if _, e := c.Config("state", ""); e != nil {
		return e
	}
	if c.Scheduled || c.DailyAt != "" {
		if _, e := c.Next(time.Now()); e != nil {
			return e
		}
	}
	return nil
}

// Configは、fws crawlに渡す設定を作る。
func (c Crawler) Config(state, keyFile string) (crawler.Config, error) {
	out := crawler.Config{Agent: c.Agent, Classifier: classifier.Config{Provider: c.Provider, Model: c.Model, Threshold: c.Threshold, APIKeyFile: keyFile}}
	switch c.Mode {
	case CrawlWeb:
		out.Web = &crawler.Web{Seeds: slices.Clone(c.Seeds), Wikipedia: slices.Clone(c.Wikipedia), Limit: c.Limit, Exclude: slices.Clone(c.Exclude), State: state}
	case CrawlSites:
		for _, s := range c.Seeds {
			out.Sites = append(out.Sites, crawler.Site{Start: s, Limit: c.Limit})
		}
	default:
		return out, errors.New("集め方はsitesかwebです")
	}
	return out, out.Check()
}

// Nextは、nowより後で最初に動かす時刻を返す。夏時間で存在しない時刻は、その日の近い時刻になる。
func (c Crawler) Next(now time.Time) (time.Time, error) {
	at, e := time.Parse("15:04", c.DailyAt)
	if e != nil {
		return time.Time{}, errors.New("毎日の時刻は04:00の形で指定してください")
	}
	if c.TimeZone == "" || c.TimeZone == "Local" {
		return time.Time{}, errors.New("時間帯を指定してください")
	}
	zone, e := time.LoadLocation(c.TimeZone)
	if e != nil {
		return time.Time{}, errors.New("時間帯の名前が不正です")
	}
	local := now.In(zone)
	for day := 0; ; day++ {
		next := time.Date(local.Year(), local.Month(), local.Day()+day, at.Hour(), at.Minute(), 0, 0, zone)
		if next.After(now) {
			return next, nil
		}
	}
}
