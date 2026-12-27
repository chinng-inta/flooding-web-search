// Package exclusion は、このピアが投入・検索・中継・表示しないURLとドメインの一覧を扱う（ADR-0010）。
// 一覧は手元だけで使い、他のピアへ送らない。
package exclusion

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/urlnorm"
	"gopkg.in/yaml.v3"
)

// noteは対応の記録。判定には使わず、ログにも出さない。
type note struct {
	Reason     string `yaml:"reason"`
	ReceivedAt string `yaml:"received_at"`
	Reference  string `yaml:"reference"`
}
type file struct {
	URLs []struct {
		URL  string `yaml:"url"`
		note `yaml:",inline"`
	} `yaml:"urls"`
	Domains []struct {
		Domain string `yaml:"domain"`
		note   `yaml:",inline"`
	} `yaml:"domains"`
}

// rulesは読み込み後に変更しない。差し替えはポインタごと行い、検索をロックで待たせない。
type rules struct {
	sum           [sha256.Size]byte
	urls, domains map[string]struct{}
}

// Listは除外の一覧。nilは設定なしを表し、何も除外しない。
type List struct {
	path    string
	current atomic.Pointer[rules]
}

// Openは一覧を読む。指定したファイルを読めない場合は、除外漏れを防ぐため失敗する。
func Open(path string) (*List, error) {
	if path == "" {
		return nil, nil
	}
	l := &List{path: path}
	if _, e := l.Reload(); e != nil {
		return nil, fmt.Errorf("exclusion.list_file: %w", e)
	}
	return l, nil
}

// Reloadは内容が変わった場合だけ差し替える。失敗時は直前の一覧を維持する。
func (l *List) Reload() (bool, error) {
	f, e := os.Open(l.path)
	if e != nil {
		return false, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, config.MaxExclusionFileBytes+1))
	if e != nil {
		return false, e
	}
	if len(raw) > config.MaxExclusionFileBytes {
		return false, fmt.Errorf("ファイルが%d bytesを超えています", config.MaxExclusionFileBytes)
	}
	sum := sha256.Sum256(raw)
	if old := l.current.Load(); old != nil && old.sum == sum {
		return false, nil
	}
	r, e := parse(raw)
	if e != nil {
		return false, e
	}
	r.sum = sum
	l.current.Store(r)
	return true, nil
}

func parse(raw []byte) (*rules, error) {
	var v file
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if e := d.Decode(&v); e != nil && e != io.EOF {
		return nil, e
	}
	if v.URLs == nil && v.Domains == nil {
		// 書き換え途中の空ファイルを「除外なし」と解釈しない。
		return nil, errors.New("urlsもdomainsもありません。除外がない場合はurls: []と書いてください")
	}
	var trailing any
	if e := d.Decode(&trailing); e != io.EOF {
		return nil, errors.New("単一のYAML documentにしてください")
	}
	r := &rules{urls: make(map[string]struct{}, len(v.URLs)), domains: make(map[string]struct{}, len(v.Domains))}
	// 除外した対象をログに残さないよう、エラーには値でなく何件目かを書く。
	for i, x := range v.URLs {
		t, e := split(x.URL)
		if e == nil {
			e = x.validate()
		}
		if e != nil {
			return nil, fmt.Errorf("urlsの%d件目: %w", i+1, e)
		}
		r.urls[t.key] = struct{}{}
	}
	for i, x := range v.Domains {
		host, e := domain(x.Domain)
		if e == nil {
			e = x.validate()
		}
		if e != nil {
			return nil, fmt.Errorf("domainsの%d件目: %w", i+1, e)
		}
		r.domains[host] = struct{}{}
	}
	return r, nil
}

func (n note) validate() error {
	if n.ReceivedAt == "" {
		return nil
	}
	if _, e := time.Parse(time.DateOnly, n.ReceivedAt); e != nil {
		return errors.New("received_atは2026-01-31の形式で書いてください")
	}
	return nil
}

// domainは一覧のドメインを、URLのホストと同じ形にそろえる。
func domain(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if address, e := netip.ParseAddr(raw); e == nil && address.Zone() == "" {
		return address.Unmap().String(), nil
	}
	if strings.ContainsAny(raw, "/:@?#%*[]\\") {
		return "", errors.New("ドメイン名だけを書いてください。http://、ポート、パス、*は不要です")
	}
	t, e := split("https://" + raw + "/")
	if e != nil {
		return "", e
	}
	if !strings.Contains(t.host, ".") {
		return "", errors.New("「com」のような1語のドメインは指定できません")
	}
	return t.host, nil
}

// targetは照合に使う形。keyはhttpとhttps、既定のポートの有無を区別しない。
type target struct{ key, host string }

func split(raw string) (target, error) {
	normalized, e := urlnorm.Normalize(raw)
	if e != nil {
		// url.ErrorはURL全体を含むため、理由だけを取り出す。
		var parse *url.Error
		if errors.As(e, &parse) {
			e = parse.Err
		}
		return target{}, e
	}
	_, rest, _ := strings.Cut(normalized, "://")
	slash := strings.IndexByte(rest, '/') // 正規化したURLには必ずある
	host, port, e := net.SplitHostPort(rest[:slash])
	if e != nil {
		host, port = strings.Trim(rest[:slash], "[]"), ""
	}
	if port == "80" || port == "443" {
		port = ""
	}
	return target{key: host + " " + port + rest[slash:], host: host}, nil
}

func (r *rules) match(raw string) bool {
	t, e := split(raw)
	if e != nil {
		return true // 判定できないURLは通さない。通常は手前の検証で拒否済み。
	}
	if _, ok := r.urls[t.key]; ok {
		return true
	}
	if _, ok := r.domains[t.host]; ok {
		return true
	}
	if _, e := netip.ParseAddr(t.host); e == nil {
		return false // IPアドレスに上位のドメインはない
	}
	for host := t.host; ; {
		_, parent, ok := strings.Cut(host, ".")
		if !ok {
			return false
		}
		if _, ok = r.domains[parent]; ok {
			return true
		}
		host = parent
	}
}

func (l *List) rules() *rules {
	if l == nil {
		return nil
	}
	if r := l.current.Load(); len(r.urls)+len(r.domains) > 0 {
		return r
	}
	return nil
}

// Excludesは、実際のURLと申告された正規化URLのどちらかが一覧に当たるかを返す。
// 正規化URLは出所ピアの申告なので、それだけでは判定しない。
func (l *List) Excludes(rawURL, canonical string) bool {
	r := l.rules()
	return r != nil && (r.match(rawURL) || canonical != "" && canonical != rawURL && r.match(canonical))
}

// Filterは投入してよいレコードと、除外した件数を返す。
func (l *List) Filter(recs []record.Record) ([]record.Record, int) {
	if l.rules() == nil {
		return recs, 0
	}
	kept := make([]record.Record, 0, len(recs))
	for _, r := range recs {
		if !l.Excludes(r.URL, r.CanonicalURL) {
			kept = append(kept, r)
		}
	}
	return kept, len(recs) - len(kept)
}

// Watchは一覧を定期的に確認する。ctxの終了まで戻らない。
func (l *List) Watch(ctx context.Context, interval time.Duration) {
	if l == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		changed, e := l.Reload()
		if e != nil {
			if e.Error() != last {
				slog.Warn("除外リストの再読み込みに失敗。直前の一覧を継続", "error", e, "peer_id", "", "query_id", "", "hops_remaining", 0)
			}
			last = e.Error()
			continue
		}
		if changed || last != "" {
			r := l.current.Load()
			slog.Info("除外リストを再読み込み", "urls", len(r.urls), "domains", len(r.domains), "peer_id", "", "query_id", "", "hops_remaining", 0)
		}
		last = ""
	}
}
