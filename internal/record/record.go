package record

import (
	"bufio"
	"encoding/json"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/urlnorm"
	"io"
	"math"
	"regexp"
	"strings"
	"time"
)

type Category struct {
	Path        string  `json:"path"`
	Probability float64 `json:"p"`
}
type Classification struct {
	Model           string `json:"model"`
	TaxonomyVersion string `json:"taxonomy_version"`
}
type Record struct {
	URL          string         `json:"url"`
	CanonicalURL string         `json:"canonical_url,omitempty"`
	Title        string         `json:"title"`
	Description  string         `json:"description"`
	Lang         string         `json:"lang,omitempty"`
	ContentType  string         `json:"content_type,omitempty"`
	Categories   []Category     `json:"categories,omitempty"`
	Quality      float64        `json:"quality,omitempty"`
	ContentHash  string         `json:"content_hash,omitempty"`
	FetchedAt    time.Time      `json:"fetched_at"`
	Classifier   Classification `json:"classifier"`
	PeerID       string         `json:"peer_id,omitempty"`
	Sig          string         `json:"sig,omitempty"`
}

func HTTPURL(s string) error {
	_, e := urlnorm.Normalize(s)
	return e
}

var languagePattern = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$`)

func (r Record) Validate() error {
	if err := HTTPURL(r.URL); err != nil {
		return err
	}
	if r.CanonicalURL != "" {
		if err := HTTPURL(r.CanonicalURL); err != nil {
			return err
		}
	}
	if strings.TrimSpace(r.Title) == "" || len(r.Title) > config.MaxTitleBytes || len(r.Description) > config.MaxDescriptionBytes || len(r.URL) > config.MaxURLBytes || len(r.CanonicalURL) > config.MaxCanonicalURLBytes || len(r.Lang) > config.MaxLanguageBytes {
		return fmt.Errorf("タイトル必須、レコード文字数制限を超えています")
	}
	if r.Quality < 0 || r.Quality > 100 || math.IsNaN(r.Quality) || math.IsInf(r.Quality, 0) {
		return fmt.Errorf("qualityは0〜100です")
	}
	switch r.ContentType {
	case "", "article", "docs", "forum", "product", "listing", "other":
	default:
		return fmt.Errorf("content_typeが不正です")
	}
	if r.Lang != "" && !languagePattern.MatchString(r.Lang) {
		return fmt.Errorf("langが不正です")
	}
	if r.PeerID != "" {
		if _, e := identity.ParsePeerID(r.PeerID); e != nil {
			return e
		}
	}
	if len(r.Categories) > config.MaxFilterItems {
		return fmt.Errorf("カテゴリ数上限超過")
	}
	for _, c := range r.Categories {
		if !strings.HasPrefix(c.Path, "/") || len(c.Path) > config.MaxFilterBytes || c.Probability < 0 || c.Probability > 1 || math.IsNaN(c.Probability) || math.IsInf(c.Probability, 0) {
			return fmt.Errorf("カテゴリが不正です")
		}
	}
	return nil
}
func (r Record) Normalize(peer string) (Record, error) {
	r.URL = strings.TrimSpace(r.URL)
	r.Lang = strings.ToLower(r.Lang)
	if e := r.Validate(); e != nil {
		return r, e
	}
	key := r.CanonicalURL
	if key == "" {
		key = r.URL
	}
	var e error
	r.CanonicalURL, e = urlnorm.Normalize(key)
	if e != nil {
		return r, e
	}
	if len(r.CanonicalURL) > config.MaxCanonicalURLBytes {
		return r, fmt.Errorf("正規化canonical_urlの長さ上限超過")
	}
	if r.PeerID == "" {
		r.PeerID = peer
	}
	if r.FetchedAt.IsZero() {
		r.FetchedAt = time.Now().UTC()
	}
	if r.Classifier.Model == "" {
		r.Classifier.Model = "none"
	}
	return r, nil
}

// ReadJSONL は全行を検証する。破損行を無視して部分投入しない。
func ReadJSONL(rd io.Reader) ([]Record, error) {
	s := bufio.NewScanner(rd)
	s.Buffer(make([]byte, config.MaxQueryTextBytes), config.MaxRecordLineBytes)
	var records []Record
	line := 0
	for s.Scan() {
		line++
		text := s.Text()
		if line == 1 {
			text = strings.TrimPrefix(text, "\ufeff")
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal([]byte(text), &r); err != nil {
			return nil, fmt.Errorf("JSONL %d行 URL %q: %w", line, r.URL, err)
		}
		if err := r.Validate(); err != nil {
			return nil, fmt.Errorf("JSONL %d行 URL %q: %w", line, r.URL, err)
		}
		records = append(records, r)
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("JSONL %d行: %w", line+1, err)
	}
	return records, nil
}
