package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/api"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/crawler"
	"github.com/chinng-inta/flooding-web-search/internal/dictionary"
	"github.com/chinng-inta/flooding-web-search/internal/exclusion"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	idx "github.com/chinng-inta/flooding-web-search/internal/index/bleve"
	"github.com/chinng-inta/flooding-web-search/internal/mcpserver"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func client(endpoint string) (*http.Client, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.Host == "" || u.Scheme != "http" {
		return nil, fmt.Errorf("ローカルHTTP APIのURLが必要です")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("API接続先はループバックIP限定です")
	}
	return &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}, nil
}
func get(endpoint, path string) error {
	c, e := client(endpoint)
	if e != nil {
		return e
	}
	return show(c.Get(endpoint + path))
}
func show(res *http.Response, e error) error {
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("API応答 %d: %s", res.StatusCode, b)
	}
	_, e = io.Copy(os.Stdout, res.Body)
	return e
}

// readInputはファイルか標準入力をすべて読む。
func readInput(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

// urlsは索引のキーになるURLを返す。
func urls(recs []record.Record) []string {
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		u := r.CanonicalURL
		if u == "" {
			u = r.URL
		}
		out = append(out, u)
	}
	return out
}

// adminは稼働中のfwsdへ、合言葉を付けて依頼する。bodyがnilなら読み出しだけを行う。
func admin(c config.Config, path, kind string, body []byte) error {
	method := http.MethodPost
	if body == nil {
		method = http.MethodGet
	}
	return show(adminDo(c, method, path, kind, body))
}
func adminDo(c config.Config, method, path, kind string, body []byte) (*http.Response, error) {
	token, e := api.ReadToken(c.AdminTokenPath())
	if e != nil {
		return nil, fmt.Errorf("管理用の合言葉を読めません。fwsdが稼働中で、同じ設定ファイルと利用者で実行しているか確認してください: %w", e)
	}
	endpoint := "http://" + c.APIListen
	h, e := client(endpoint)
	if e != nil {
		return nil, e
	}
	h.Timeout = config.AdminTimeout
	req, e := http.NewRequest(method, endpoint+path, bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	return h.Do(req)
}

// crawlは、書き出しながら巡回し、サイトごとの結果を標準エラー出力に出す。途中で止まっても、書き出した分は残る。
func crawl(path, out string, attached bool) error {
	c, e := crawler.Load(path)
	if e != nil {
		return e
	}
	cl, e := c.NewClassifier()
	if e != nil {
		return e
	}
	w := os.Stdout
	if out != "-" {
		mode := os.O_TRUNC
		if c.Web != nil {
			mode = os.O_APPEND // 一度取得したページは取得しないので、投入前の結果を消さない。
		}
		if w, e = os.OpenFile(out, os.O_CREATE|os.O_WRONLY|mode, 0o644); e != nil {
			return e
		}
		defer w.Close()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if attached {
		// 起動したfwsdが止まるか、中止を頼むと、標準入力が閉じる。
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if c.Web != nil {
		report, e := crawler.New(c, cl).RunWeb(ctx, func(r record.Record) error { return enc.Encode(r) })
		b, _ := json.Marshal(report)
		fmt.Fprintln(os.Stderr, string(b))
		if e == nil && out != "-" {
			e = w.Close()
		}
		if e == nil && report.Records == 0 {
			e = fmt.Errorf("書き出せるページがありませんでした")
		}
		return e
	}
	reports, e := crawler.New(c, cl).Run(ctx, func(r record.Record) error { return enc.Encode(r) })
	records, failed := 0, 0
	for _, r := range reports {
		records += r.Records
		if r.Error != "" {
			failed++
		}
		b, _ := json.Marshal(r)
		fmt.Fprintln(os.Stderr, string(b))
	}
	if e == nil && out != "-" {
		e = w.Close()
	}
	if e == nil && records == 0 && failed > 0 {
		e = fmt.Errorf("どのサイトからも書き出せませんでした")
	}
	return e
}
func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("使い方: fws start|crawl|ingest|delete|search|ui|protect|mcp|keygen|dictionary|status|health|metrics|version")
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "crawl":
		cfg := f.String("config", "crawl.yaml", "巡回の設定ファイル")
		out := f.String("out", "", "書き出すJSONLファイル。-なら標準出力")
		attached := f.Bool("until-stdin-closes", false, "標準入力が閉じたら止める。fwsdが使う")
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		if *out == "" {
			return fmt.Errorf("-outは必須です")
		}
		return crawl(*cfg, *out, *attached)
	case "ingest", "delete":
		cfg := f.String("config", "config.yaml", "設定ファイル")
		file := f.String("file", "", "JSONLファイル。-なら標準入力")
		live := f.Bool("live", false, "稼働中のfwsdに依頼し、止めずに反映する")
		var target *string
		if args[0] == "delete" {
			target = f.String("url", "", "削除するURL（-fileの代わり）")
		}
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		if target != nil && *target != "" {
			if *file != "" {
				return fmt.Errorf("-fileと-urlは同時に指定できません")
			}
		} else if *file == "" {
			return fmt.Errorf("-fileは必須です")
		}
		c, e := config.Load(*cfg)
		if e != nil {
			return e
		}
		var recs []record.Record
		var raw []byte
		if *file != "" {
			if raw, e = readInput(*file); e != nil {
				return e
			}
			if recs, e = record.ReadJSONL(bytes.NewReader(raw)); e != nil {
				return e
			}
		} else {
			if e = record.HTTPURL(*target); e != nil {
				return e
			}
			recs = []record.Record{{URL: *target}}
		}
		if *live {
			if args[0] == "ingest" {
				return admin(c, "/v1/admin/records", "application/x-ndjson", raw)
			}
			if raw, e = json.Marshal(map[string][]string{"urls": urls(recs)}); e != nil {
				return e
			}
			return admin(c, "/v1/admin/records/delete", "application/json", raw)
		}
		// 削除は、一覧が壊れていても除外中の文書でも行えるようにする。
		var excluded *exclusion.List
		if args[0] == "ingest" {
			if excluded, e = exclusion.Open(c.Exclusion.ListFile); e != nil {
				return e
			}
		}
		recs, skipped := excluded.Filter(recs)
		id, e := identity.LoadOrCreate(c.KeyPath)
		if e != nil {
			return e
		}
		if e = dictionary.Load(context.Background(), c.DictionaryPath()); e != nil {
			return e
		}
		store, e := idx.Open(c.IndexPath, id.PeerID())
		if e != nil {
			return fmt.Errorf("索引を開けません。fwsdが稼働中なら-liveを付けるか、fwsdを停止してください: %w", e)
		}
		defer store.Close()
		if args[0] == "delete" {
			e = store.Delete(context.Background(), urls(recs))
		} else {
			e = store.Upsert(context.Background(), recs)
		}
		if e != nil {
			return e
		}
		result := map[string]interface{}{"records": len(recs), "peer_id": id.PeerID()}
		if excluded != nil {
			result["excluded"] = skipped
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	case "version":
		fmt.Printf("%s (protocol %s)\nライセンス: %s\nソースコード: %s\n", version.String(), protocol.Version, version.License, version.Source())
		return nil
	case "keygen":
		path := f.String("out", "data/identity.key", "鍵の保存先")
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		id, e := identity.LoadOrCreate(*path)
		if e != nil {
			return e
		}
		fmt.Println(id.PeerID())
		return nil
	case "dictionary":
		path := f.String("out", "", "辞書の保存先")
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		if *path == "" {
			return fmt.Errorf("-outは必須です")
		}
		if e := dictionary.Load(context.Background(), *path); e != nil {
			return e
		}
		fmt.Println(*path)
		return nil
	case "search":
		endpoint := f.String("api", "http://127.0.0.1:8080", "ローカルAPI")
		q := f.String("q", "", "検索語")
		top := f.Int("top-k", config.DefaultTopK, "件数")
		hops := f.Int("hops", config.DefaultHops, "公開ピア間ホップ数")
		timeout := f.Duration("timeout", config.QueryTimeout, "期限")
		lang := f.String("lang", "", "言語")
		category := f.String("category", "", "カテゴリ配下")
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		if *q == "" {
			return fmt.Errorf("-qは必須です")
		}
		v := url.Values{"q": {*q}}
		f.Visit(func(flag *flag.Flag) {
			switch flag.Name {
			case "top-k":
				v.Set("top_k", strconv.Itoa(*top))
			case "hops":
				v.Set("hops_remaining", strconv.Itoa(*hops))
			case "timeout":
				v.Set("timeout", timeout.String())
			}
		})
		if *lang != "" {
			v.Set("lang", *lang)
		}
		if *category != "" {
			v.Set("category", *category)
		}
		return get(*endpoint, "/v1/search?"+v.Encode())
	case "protect":
		return protect(f, args[1:])
	case "start":
		return start(f, args[1:])
	case "ui":
		return ui(f, args[1:])
	case "mcp":
		endpoint := f.String("api", "http://127.0.0.1:8080", "ローカルAPI")
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		c, e := client(*endpoint)
		if e != nil {
			return e
		}
		s, e := mcpserver.New(strings.TrimRight(*endpoint, "/"), c)
		if e != nil {
			return e
		}
		// 標準出力はMCPの通信だけに使う。標準入力が閉じたら終わる。
		return s.Run(context.Background(), &mcp.StdioTransport{})
	case "status", "metrics":
		endpoint := f.String("api", "http://127.0.0.1:8080", "ローカルAPI")
		var detail *bool
		var cfg *string
		if args[0] == "status" {
			detail = f.Bool("detail", false, "接続中のピア・拒否数・版・証明書も表示する（-configが必要）")
			cfg = f.String("config", "config.yaml", "設定ファイル。-detailで使う")
		}
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		if detail != nil && *detail {
			c, e := config.Load(*cfg)
			if e != nil {
				return e
			}
			return admin(c, "/v1/admin/status", "", nil)
		}
		path := "/v1/status"
		if args[0] == "metrics" {
			path = "/metrics"
		}
		return get(*endpoint, path)
	case "health":
		endpoint := f.String("api", "http://127.0.0.1:8080", "ローカルAPI")
		ready := f.Bool("ready", false, "検索を受けられる状態かも確認する")
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		if *ready {
			return get(*endpoint, "/readyz")
		}
		return get(*endpoint, "/healthz")
	default:
		return fmt.Errorf("未対応のコマンド: %s", args[0])
	}
}
func main() {
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
