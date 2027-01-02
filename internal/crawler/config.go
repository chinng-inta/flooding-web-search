package crawler

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/chinng-inta/flooding-web-search/internal/classifier"
	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// Configは巡回の設定。ピアの設定ファイルとは別に置く。
type Config struct {
	Agent string `yaml:"agent"`
	Sites []Site `yaml:"sites"`
	// Webは、リンクをたどってWeb全体へ広げる巡回。sitesとは併用しない。
	Web *Web `yaml:"web"`
	// AllowPrivateは、家庭内や社内のアドレスの取得を許す。既定では、誤って公開しないよう断る。
	AllowPrivate bool              `yaml:"allow_private"`
	Classifier   classifier.Config `yaml:"classifier"`
}

type Site struct {
	Start       string        `yaml:"start"`
	Limit       int           `yaml:"limit"`
	Delay       time.Duration `yaml:"delay"`
	Categories  []string      `yaml:"categories"`
	Description bool          `yaml:"description"`
}

func Load(path string) (Config, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return Config{}, e
	}
	return Parse(b)
}

// Parseは設定の内容を読む。
func Parse(b []byte) (Config, error) {
	var c Config
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if e := d.Decode(&c); e != nil && !errors.Is(e, io.EOF) {
		return c, e
	}
	return c, c.prepare()
}

// ValidAgentは、名乗りに使える文字列かを返す。
func ValidAgent(agent string) bool {
	return agentToken.MatchString(agent) && !strings.ContainsFunc(agent, func(r rune) bool { return r < ' ' || r > '~' })
}

// Checkは、ファイルから読んだときと同じように内容を確かめ、省いた値を補う。
func (c *Config) Check() error { return c.prepare() }

func (c *Config) prepare() error {
	if !ValidAgent(c.Agent) {
		return fmt.Errorf(`agentは英字で始まるASCII文字で、名前と連絡先を書いてください。例: "my-crawler/1.0 (+https://www.example.net/bot)"`)
	}
	if (len(c.Sites) == 0) == (c.Web == nil) {
		return fmt.Errorf("sitesかwebの、どちらか一方を書いてください")
	}
	if c.Web != nil {
		if c.Classifier.Provider == "" || c.Classifier.Provider == "none" {
			return fmt.Errorf("webには、有害なページを除くためのclassifierが必要です")
		}
		return c.Web.prepare()
	}
	seen := map[string]bool{}
	for i := range c.Sites {
		s := &c.Sites[i]
		start := absolute(s.Start, "")
		if start == "" {
			return fmt.Errorf("sites[%d].startはhttpかhttpsのURLにしてください: %q", i, s.Start)
		}
		s.Start = start
		// 同じホストを並べると、間隔をあける決まりが守れない。
		u, _ := url.Parse(start)
		if seen[u.Host] {
			return fmt.Errorf("sitesに同じホストが複数あります: %s", u.Host)
		}
		seen[u.Host] = true
		if s.Limit == 0 {
			s.Limit = 50
		}
		if s.Delay == 0 {
			s.Delay = 5 * time.Second
		}
		if s.Limit < 1 || s.Limit > maxLimit || s.Delay < time.Second || s.Delay > maxDelay {
			return fmt.Errorf("sites[%d]のlimitは1〜%d、delayは1s〜%vです", i, maxLimit, maxDelay)
		}
		if len(s.Categories) >= config.MaxFilterItems-1 {
			return fmt.Errorf("sites[%d]のcategoriesが多すぎます", i)
		}
		for _, category := range s.Categories {
			if !strings.HasPrefix(category, "/") || len(category) > config.MaxFilterBytes {
				return fmt.Errorf("sites[%d]のcategoriesは/で始めてください: %q", i, category)
			}
		}
	}
	return nil
}

// NewClassifierは、設定した分類サービスを用意する。鍵はファイルか環境変数から読む。
func (c Config) NewClassifier() (classifier.Classifier, error) {
	key := os.Getenv(classifier.KeyEnv(c.Classifier.Provider))
	if c.Classifier.APIKeyFile != "" {
		b, e := os.ReadFile(c.Classifier.APIKeyFile)
		if e != nil {
			return nil, fmt.Errorf("APIキーのファイルを読めません: %w", e)
		}
		key = string(b)
	}
	return classifier.New(c.Classifier, key)
}
