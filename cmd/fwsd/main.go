package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/admission"
	"github.com/chinng-inta/flooding-web-search/internal/alert"
	"github.com/chinng-inta/flooding-web-search/internal/api"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/crawljob"
	"github.com/chinng-inta/flooding-web-search/internal/dictionary"
	"github.com/chinng-inta/flooding-web-search/internal/exclusion"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	idx "github.com/chinng-inta/flooding-web-search/internal/index/bleve"
	"github.com/chinng-inta/flooding-web-search/internal/mcpserver"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/peering"
	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/settings"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/chinng-inta/flooding-web-search/internal/transport/ws"
	"github.com/chinng-inta/flooding-web-search/internal/version"
	"github.com/chinng-inta/flooding-web-search/internal/webui"
)

// runはstopの終了を停止の合図とし、進行中の処理を順に終えてから戻る。
func run(stop context.Context, path string) error {
	c, e := config.Load(path)
	if e != nil {
		return e
	}
	excluded, e := exclusion.Open(c.Exclusion.ListFile)
	if e != nil {
		return e
	}
	store, e := settings.Open(c.SettingsPath(), c)
	if e != nil {
		return e
	}
	protected, e := queryguard.Open(c.QueryGuardPath())
	if e != nil {
		return e
	}
	var recs []record.Record
	if c.SeedFile != "" {
		f, err := os.Open(c.SeedFile)
		if err != nil {
			return err
		}
		recs, e = record.ReadJSONL(f)
		f.Close()
		if e != nil {
			return e
		}
	}
	id, e := identity.LoadOrCreate(c.KeyPath)
	if e != nil {
		return e
	}
	if e = dictionary.Load(stop, c.DictionaryPath()); e != nil {
		return e
	}
	index, e := idx.Open(c.IndexPath, id.PeerID())
	if e != nil {
		return e
	}
	defer index.Close()
	recs, skipped := excluded.Filter(recs)
	if c.SeedFile != "" {
		seeded, e := index.Seed(context.Background(), recs)
		if e != nil {
			return e
		}
		if !seeded {
			skipped = 0
			slog.Info("初期データは投入済みのため省略。追加と更新にはfws ingestを使用", "records", len(recs), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
		}
	}
	if skipped > 0 {
		slog.Info("除外リストにより初期データの投入を省略", "excluded", skipped, "records", len(recs), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
	}
	// 停止の合図と処理の取消しを分け、合図の後も進行中の検索を続けられるようにする。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	list, e := admission.Open(c)
	if e != nil {
		return e
	}
	n := node.New(ctx, c, id, index)
	n.Admission = list
	n.Guard = protected
	n.UseExclusion(excluded)
	go excluded.Watch(ctx, config.ExclusionReloadInterval)
	defer n.Close()
	t := ws.New(id, c)
	t.Admission = list
	serving := store.Serving(store.Get())
	n.SetServe(serving)
	t.SetServe(serving)
	defer t.Close()
	go list.Watch(ctx, config.AdmissionReloadInterval, t.EnforceAdmission)
	standings := c.StandingPath()
	if e = n.LoadStandings(standings); e != nil {
		slog.Warn("相手ピアの記録を読めないため、空で開始", "error", e, "path", standings, "peer_id", "", "query_id", "", "hops_remaining", 0)
	}
	save := func() {
		if e := n.SaveStandings(standings); e != nil {
			slog.Warn("相手ピアの記録の保存に失敗", "error", e, "path", standings, "peer_id", "", "query_id", "", "hops_remaining", 0)
		}
	}
	defer save()
	go func() {
		ticker := time.NewTicker(config.StandingSaveInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				save()
			}
		}
	}()
	errs := make(chan error, 3)
	options := api.Options{Guard: protected, NotReady: func() []string { return notReady(c, t) }}
	options.Certificate = func() *api.Certificate {
		s, ok := t.Certificate(false)
		if !ok {
			return nil
		}
		return &api.Certificate{State: alert.CertificateState(s, c.Alerts.CertificateWarnBefore, time.Now()), CertificateStatus: s}
	}
	tokenPath := c.AdminTokenPath()
	if options.Token, e = api.CreateToken(tokenPath); e != nil {
		// 読み取り専用の場所に鍵を置く既存の構成でも、検索は続けられるようにする。
		slog.Warn("管理用の合言葉を保存できないため、稼働中の管理操作を無効にして起動", "error", e, "path", tokenPath, "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
	} else {
		defer os.Remove(tokenPath)
	}
	apiCtx, stopAPI := context.WithCancel(ctx)
	defer stopAPI()
	links := peering.New(t, n)
	crawlCtx, stopCrawl := context.WithCancel(ctx)
	defer stopCrawl()
	crawl := &crawljob.Runner{
		Dir: c.CrawlerDir(), Bin: crawljob.FindBinary(), Keys: crawljob.Keys{Dir: c.ClassifierKeyDir()},
		Settings: func() settings.Crawler { return store.Get().Crawler },
		Filter: func(recs []record.Record) ([]record.Record, int) {
			kept, excluded, _ := n.FilterExcluded(recs)
			return kept, excluded
		},
		Ingest: func(ctx context.Context, recs []record.Record) (int, int, error) {
			kept, excluded, _ := n.FilterExcluded(recs)
			if _, e := n.Upsert(ctx, kept); e != nil {
				return 0, excluded, e
			}
			return len(kept), excluded, nil
		},
	}
	if e = crawl.Open(); e != nil {
		return fmt.Errorf("巡回の記録: %w", e)
	}
	uiDone := make(chan struct{})
	if c.UI.Listen == "" {
		close(uiDone)
	} else {
		screen := &webui.Server{Node: n, Settings: store, Links: links, Prober: t, Guard: protected, Crawler: crawl, Context: crawlCtx}
		h := screen.Handler()
		l, e := net.Listen("tcp", c.UI.Listen)
		if e != nil {
			return fmt.Errorf("ui.listen: %w", e)
		}
		address := l.Addr().(*net.TCPAddr)
		if !address.IP.IsLoopback() {
			slog.Warn("画面を、このPCの外からも届きうるアドレスで待ち受ける。コンテナでは、ポートの公開先を127.0.0.1に限ること", "listen", address.String(), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
		}
		slog.Info("画面の待ち受けを開始。fws uiで開く", "listen", address.String(), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
		options.UILink = func() string { return screen.Link(strconv.Itoa(address.Port)) }
		go func() {
			defer close(uiDone)
			if e := webui.Serve(apiCtx, l, h); e != nil {
				errs <- e
			}
		}()
	}
	apiDone := make(chan error, 1)
	go func() { apiDone <- api.Serve(apiCtx, c.APIListen, n, options) }()
	mcpDone := make(chan struct{})
	if c.MCP.Listen == "" {
		close(mcpDone)
	} else {
		h, e := mcpHandler(c)
		if e != nil {
			return e
		}
		l, e := net.Listen("tcp", c.MCP.Listen)
		if e != nil {
			return fmt.Errorf("mcp.listen: %w", e)
		}
		if ip := l.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
			slog.Warn("MCPを暗号化せずに待ち受ける。検索語と合言葉は、同じネットワークから読み取られうる", "listen", l.Addr().String(), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
		}
		slog.Info("MCPの待ち受けを開始", "listen", l.Addr().String(), "path", mcpserver.Path, "token_file", c.MCPTokenPath(), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
		go func() {
			defer close(mcpDone)
			if e := mcpserver.Serve(apiCtx, l, h); e != nil {
				errs <- e
			}
		}()
	}
	if c.Public {
		go func() { errs <- t.Listen(ctx, c.Listen, n) }()
	}
	if c.Public && c.TLSCert != "" {
		monitor := &alert.CertificateMonitor{Check: func() (transport.CertificateStatus, bool) { return t.Certificate(true) }, WarnBefore: c.Alerts.CertificateWarnBefore, Send: alert.Webhook(c.Alerts.WebhookURL), PeerID: id.PeerID()}
		go monitor.Run(ctx, config.CertificateReloadInterval)
	}
	links.Set(store.Peers(store.Get()))
	linksDone := make(chan struct{})
	go func() { defer close(linksDone); links.Run(ctx) }()
	defer func() { cancel(); <-linksDone }()
	crawlDone := make(chan struct{})
	go func() {
		defer close(crawlDone)
		if store.Locked() {
			return // 公開ピアでは、画面の設定で巡回しない
		}
		crawl.Loop(crawlCtx)
	}()
	slog.Info("ノード起動", "version", version.String(), "source", version.Source(), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0, "public", c.Public, "serve", serving, "api", c.APIListen)
	apiRunning := true
	select {
	case <-stop.Done():
		e = nil
	case e = <-apiDone:
		apiRunning = false
		if e == nil {
			e = errUnexpectedStop
		}
	case e = <-errs:
		if e == nil {
			e = errUnexpectedStop
		}
	}
	// 1. 新しい検索・接続を断る。2. 進行中の検索を待つ。3. 相手へ停止を知らせて閉じる。
	// 4. APIの応答を書き終える。記録の保存と索引を閉じるのは、その後のdeferで行う。
	started := time.Now()
	slog.Info("停止処理を開始", "drain_timeout", c.Limits.DrainTimeout.String(), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
	stopCrawl() // 集めた分を残して止まる
	n.StopAccepting()
	t.StopAccepting()
	wait, done := context.WithTimeout(ctx, c.Limits.DrainTimeout)
	remaining := n.Drain(wait)
	done()
	if remaining > 0 {
		slog.Warn("期限までに終わらない処理を打ち切り", "remaining", remaining, "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
	}
	t.Shutdown()
	n.Close()
	stopAPI()
	<-crawlDone
	<-mcpDone
	<-uiDone
	if apiRunning {
		<-apiDone
	}
	slog.Info("停止処理を完了", "remaining", remaining, "elapsed_ms", time.Since(started).Milliseconds(), "peer_id", id.PeerID(), "query_id", "", "hops_remaining", 0)
	return e
}

// mcpHandlerは、このfwsdのローカルAPIに検索を頼むMCPの窓口を作る。
func mcpHandler(c config.Config) (http.Handler, error) {
	token, e := mcpserver.LoadToken(c.MCPTokenPath())
	if e != nil {
		return nil, e
	}
	client := &http.Client{Transport: &http.Transport{}}
	s, e := mcpserver.New("http://"+c.APIListen, client)
	if e != nil {
		return nil, e
	}
	return mcpserver.Handler(s, token), nil
}

var errUnexpectedStop = errors.New("サーバーが予期せず停止しました")

// notReadyは、公開ピアとして新しい接続を受けられない理由を返す。
func notReady(c config.Config, t *ws.Transport) []string {
	if !c.Public {
		return nil
	}
	if !t.Listening() {
		return []string{"not_listening"}
	}
	if s, ok := t.Certificate(false); ok && !time.Now().Before(s.NotAfter) {
		return []string{alert.CertificateExpired}
	}
	return nil
}
func main() {
	path := flag.String("config", "config.yaml", "設定ファイル")
	attached := flag.Bool("until-stdin-closes", false, "標準入力が閉じたら止める。fws startが使う")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	// 2回目の合図では待たずに終了できるよう、既定の動作へ戻す。
	context.AfterFunc(stop, cancel)
	if *attached {
		// 端末を閉じた合図では即座に終わらず、fws startが止まって標準入力が閉じるのを待って、順に終える。
		signal.Ignore(syscall.SIGHUP)
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
	}
	if e := run(stop, *path); e != nil {
		slog.Error("ノード停止", "error", e, "peer_id", "", "query_id", "", "hops_remaining", 0)
		os.Exit(1)
	}
}
