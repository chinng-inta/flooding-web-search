package crawljob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/settings"
)

// 試験の実行ファイルを、fws crawlの代わりに動かす。名乗りの先頭で振る舞いを選ぶ。
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "crawl" {
		pretend()
	}
	os.Exit(m.Run())
}

func pretend() {
	cfg, _ := os.ReadFile(os.Args[3])
	out, _ := os.OpenFile(os.Args[5], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	page := func(n int) { fmt.Fprintf(out, `{"url":"https://e.test/%d","title":"T%d"}`+"\n", n, n) }
	page(1)
	page(2)
	switch {
	case strings.Contains(string(cfg), "hang"):
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Fprintln(os.Stderr, "context canceled")
		os.Exit(1)
	case strings.Contains(string(cfg), "bad"):
		fmt.Fprint(out, `{"url":"https://e.test/3"`)
		fmt.Fprintln(os.Stderr, `{"hosts":1,"fetched":3,"records":2,"skipped":{"robots":1},"failed":1}`)
		fmt.Fprintln(os.Stderr, "分類サービスが止まっています")
		os.Exit(1)
	case strings.Contains(string(cfg), "env"):
		for _, pair := range os.Environ() {
			if strings.Contains(pair, "secret") {
				fmt.Fprintln(os.Stderr, pair)
				os.Exit(1)
			}
		}
	}
	fmt.Fprintln(os.Stderr, `{"hosts":1,"fetched":3,"records":2,"skipped":{"robots":1},"failed":0}`)
	os.Exit(0)
}

type fixture struct {
	*Runner
	set    settings.Crawler
	got    []record.Record
	broken bool
}

func open(t *testing.T, dir, agent string) *fixture {
	t.Helper()
	f := &fixture{set: settings.Crawler{Mode: settings.CrawlSites, Agent: agent + "/1.0 (+https://www.example.net/bot)", Seeds: []string{"https://e.test/"}, Limit: 5}}
	f.Runner = &Runner{Dir: dir, Bin: os.Args[0], Keys: Keys{dir + "-keys"}, Settings: func() settings.Crawler { return f.set },
		Filter: func(in []record.Record) ([]record.Record, int) {
			var kept []record.Record
			for _, r := range in {
				if r.URL != "https://e.test/2" {
					kept = append(kept, r)
				}
			}
			return kept, len(in) - len(kept)
		},
		Ingest: func(_ context.Context, in []record.Record) (int, int, error) {
			if f.broken {
				return 0, 0, errors.New("索引に書けません")
			}
			f.got = append(f.got, in...)
			return len(in), 0, nil
		}}
	if e := f.Open(); e != nil {
		t.Fatal(e)
	}
	return f
}

func TestResultsWaitForApproval(t *testing.T) {
	dir := t.TempDir()
	f := open(t, dir, "ok")
	ctx := context.Background()
	if e := f.Start(ctx, false); e != nil {
		t.Fatal(e)
	}
	if e := f.Start(ctx, false); !errors.Is(e, ErrRunning) {
		t.Fatal("二重に動く", e)
	}
	f.Wait()
	_, last, _ := f.Status()
	if last.Result != ResultOK || last.Fetched != 3 || last.Skipped["robots"] != 1 || last.Excluded != 1 || len(f.got) != 0 {
		t.Fatalf("%+v %v", last, f.got)
	}
	// 再起動しても残り、もう一度集めても重ならない。
	f = open(t, dir, "ok")
	_ = f.Start(ctx, false)
	f.Wait()
	p, e := f.Pending()
	if e != nil || len(p) != 1 {
		t.Fatal(p, e)
	}
	seen := []string{Version(p[0])}
	if _, _, e := f.Resolve(ctx, append(seen, "https://e.test/9"), nil); !errors.Is(e, ErrChanged) || len(f.got) != 0 {
		t.Fatal("見ていない一覧を入れた", e)
	}
	f.broken = true
	if _, _, e := f.Resolve(ctx, seen, nil); e == nil {
		t.Fatal("失敗を隠した")
	}
	f.broken = false
	if n, _, e := f.Resolve(ctx, seen, nil); n != 1 || e != nil || len(f.got) != 1 {
		t.Fatal(n, e)
	}
	if p, _ := f.Pending(); len(p) != 0 {
		t.Fatal(p)
	}
}

// 確認している間に同じURLの内容が変わったら、見ていない内容を索引に入れない。
func TestChangedPageNeedsAnotherLook(t *testing.T) {
	f := open(t, t.TempDir(), "ok")
	ctx := context.Background()
	page := record.Record{URL: "https://e.test/1", Title: "A", FetchedAt: time.Now().UTC()}
	put := func() []string {
		t.Helper()
		if e := f.addPending([]record.Record{page}); e != nil {
			t.Fatal(e)
		}
		p, e := f.Pending()
		if e != nil || len(p) != 1 {
			t.Fatal(p, e)
		}
		return []string{Version(p[0])}
	}
	seen := put()
	page.FetchedAt = page.FetchedAt.Add(time.Hour)
	if again := put(); again[0] != seen[0] {
		t.Fatal("取得の時刻だけで、変わったと扱った")
	}
	page.Description = "B"
	latest := put()
	for _, call := range []func() (int, int, error){
		func() (int, int, error) { return f.Resolve(ctx, seen, nil) },
		func() (int, int, error) { return f.Resolve(ctx, nil, seen) },
	} {
		if _, _, e := call(); !errors.Is(e, ErrChanged) || len(f.got) != 0 {
			t.Fatal("見ていない内容を扱った", e, f.got)
		}
	}
	if n, _, e := f.Resolve(ctx, latest, nil); n != 1 || e != nil || f.got[0].Description != "B" {
		t.Fatal(n, e, f.got)
	}
}

// 自動で新しい内容を入れた後に、残っていた古い確認待ちを承認して、索引を巻き戻せない。
func TestAutoIngestRetiresOlderPending(t *testing.T) {
	for _, old := range []string{"https://e.test/1", "HTTPS://E.test:443/1#top"} {
		f := open(t, t.TempDir(), "auto")
		ctx := context.Background()
		if e := f.addPending([]record.Record{{URL: old, Title: "A"}, {URL: "https://e.test/7", Title: "other"}}); e != nil {
			t.Fatal(e)
		}
		before, _ := f.Pending()
		f.set.AutoIngest = true
		_ = f.Start(ctx, false)
		f.Wait()
		if _, _, e := f.Resolve(ctx, []string{Version(before[0])}, nil); !errors.Is(e, ErrChanged) {
			t.Fatal("古い内容を承認できた", e)
		}
		if len(f.got) != 1 || f.got[0].Title != "T1" {
			t.Fatal(f.got)
		}
		if p, _ := f.Pending(); len(p) != 1 || p[0].Title != "other" {
			t.Fatal("関係のない確認待ちまで変わった", p)
		}
		// 索引に入れられなかったときは、新しいほうだけを確認待ちに残す。
		if e := f.addPending(before[:1]); e != nil {
			t.Fatal(e)
		}
		f.broken = true
		_ = f.Start(ctx, false)
		f.Wait()
		if p, _ := f.Pending(); len(p) != 2 || p[1].Title != "T1" {
			t.Fatal(p)
		}
	}
}

// 巡回の間に手動の確認へ変えたら、始めたときの設定で索引に入れない。逆に変えても、確認を省かない。
func TestSwitchingHandlingDuringRun(t *testing.T) {
	for _, auto := range []bool{true, false} {
		f := open(t, t.TempDir(), "hang")
		var now atomic.Bool
		now.Store(auto)
		set := f.set
		f.Settings = func() settings.Crawler { s := set; s.AutoIngest = now.Load(); return s }
		if e := f.Start(context.Background(), false); e != nil {
			t.Fatal(e)
		}
		now.Store(!auto)
		f.Reschedule()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if recs, _ := readRecords(f.file("output.jsonl")); len(recs) == 2 {
				break
			}
			if time.Now().After(end) {
				t.Fatal("集まらない")
			}
		}
		f.Stop()
		f.Wait()
		if p, _ := f.Pending(); len(p) != 1 || len(f.got) != 0 {
			t.Fatal("確認せずに索引へ入れた", auto, p, f.got)
		}
	}
}

// 確認待ちに移せなかった分は、次の巡回で消えたり、確認なしで索引に入ったりしない。
func TestLeftoverIsReclaimedBeforeNextRun(t *testing.T) {
	ctx := context.Background()
	const old = `{"url":"https://e.test/old","title":"old"}` + "\n"
	dir := t.TempDir()
	f := open(t, dir, "ok")
	if e := f.claim(); e != nil {
		t.Fatal(e)
	}
	pending := f.file("pending.jsonl")
	if e := os.Mkdir(pending, 0o700); e != nil { // 読み書きできない状態を作る
		t.Fatal(e)
	}
	if e := os.WriteFile(f.file("output.jsonl"), []byte(old), 0o600); e != nil {
		t.Fatal(e)
	}
	f.set.AutoIngest = true
	if e := f.Start(ctx, false); e == nil {
		f.Wait()
		t.Fatal("移せないのに始めた")
	}
	f = open(t, dir, "auto") // 起動は止めない
	if raw, _ := os.ReadFile(f.file("output.jsonl")); string(raw) != old {
		t.Fatal("移す前に消えた", string(raw))
	}
	if e := os.Remove(pending); e != nil {
		t.Fatal(e)
	}
	f.set.AutoIngest = true
	if e := f.Start(ctx, false); e != nil {
		t.Fatal(e)
	}
	f.Wait()
	if p, _ := f.Pending(); len(p) != 1 || p[0].Title != "old" || len(f.got) != 1 || f.got[0].Title != "T1" {
		t.Fatal("前の分が、確認を待っていない", p, f.got)
	}
	// 記録がない、壊れている、失敗で終わっている場合も、起動したときに移す。
	for _, state := range []string{"", "{", `{"last":{"result":"failed"}}`} {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, ownerFile), nil, 0o600)
		if state != "" {
			_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o600)
		}
		_ = os.WriteFile(filepath.Join(dir, "output.jsonl"), []byte(old), 0o600)
		if p, _ := open(t, dir, "ok").Pending(); len(p) != 1 {
			t.Error("移していない", state)
		}
	}
}

// 自動で入れる設定でも、途中で止めた分と、fwsdが止まった分は、確認を待つ。
func TestStoppedRunWaitsForReview(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f := open(t, t.TempDir(), "hang")
		f.set.AutoIngest = true
		if e := f.Start(ctx, false); e != nil {
			t.Fatal(e)
		}
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if recs, _ := readRecords(f.file("output.jsonl")); len(recs) == 2 {
				break
			}
			if time.Now().After(end) {
				t.Fatal("集まらない")
			}
		}
		if shutdown {
			cancel()
		} else {
			f.Stop()
		}
		f.Wait()
		_, last, _ := f.Status()
		if p, _ := f.Pending(); len(p) != 1 || len(f.got) != 0 || last.Result != ResultStopped || last.Ingested != 0 {
			t.Fatal("止めた分を確認なしで入れた", shutdown, p, f.got, last)
		}
	}
}

// 自動で入れる設定でも、索引に書けない間に確認待ちが増え続けないよう、上限で止める。
func TestPendingLimitAppliesToAutoIngest(t *testing.T) {
	f := open(t, t.TempDir(), "auto")
	f.set.AutoIngest = true
	full := make([]record.Record, config.MaxPendingRecords)
	for i := range full {
		full[i] = record.Record{URL: fmt.Sprintf("https://old.test/%d", i), Title: "T"}
	}
	if e := f.writePending(full); e != nil {
		t.Fatal(e)
	}
	if e := f.Start(context.Background(), false); !errors.Is(e, ErrPendingFull) {
		t.Error("上限を超えて始めた", e)
	}
	f.Wait()
	if e := f.writePending(full[1:]); e != nil {
		t.Fatal(e)
	}
	if e := f.Start(context.Background(), false); e != nil {
		t.Error("上限の手前で始めない", e)
	}
	f.Wait()
}

// fwsdが作っていないフォルダーの中は、起動しても、画面で操作しても、変えない。
func TestForeignFilesAreLeftAlone(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{"output.jsonl": "{\"mine\":1}\ntext\n", "pending.jsonl": `{"url":"https://e.test/mine","title":"mine"}` + "\n", "state.json": `{"last":{"fetched":3}}`, "crawl.yaml": "a: 1\n", "web.db": "db"}
	for name := range files {
		for _, all := range []bool{false, true} { // 1つだけあるときと、全部あるとき
			dir := t.TempDir()
			for k, v := range files {
				if all || k == name {
					if e := os.WriteFile(filepath.Join(dir, k), []byte(v), 0o600); e != nil {
						t.Fatal(e)
					}
				}
			}
			f := open(t, dir, "auto")
			f.set.AutoIngest = true
			if e := f.Start(ctx, false); !errors.Is(e, ErrForeign) {
				t.Error("ほかの用途の場所で始めた", name, e)
			}
			f.Wait()
			f.Reschedule()
			if p, e := f.Pending(); e != nil || len(p) != 0 {
				t.Error("ほかのファイルを確認待ちとして見せた", p, e)
			}
			if _, _, e := f.Resolve(ctx, nil, nil); e == nil {
				t.Error("ほかの用途の場所に書いた")
			}
			entries, _ := os.ReadDir(dir)
			if want := map[bool]int{false: 1, true: len(files)}[all]; len(entries) != want {
				t.Error("ファイルが増減した", entries)
			}
			for _, x := range entries {
				if raw, _ := os.ReadFile(filepath.Join(dir, x.Name())); string(raw) != files[x.Name()] {
					t.Error("中身が変わった", x.Name(), string(raw))
				}
			}
		}
	}
	// 使っていなければ、起動しただけでは何も作らない。
	dir := filepath.Join(t.TempDir(), "crawler")
	f := open(t, dir, "ok")
	if _, e := os.Stat(dir); !os.IsNotExist(e) {
		t.Error("起動しただけで作った", e)
	}
	if e := f.Start(ctx, false); e != nil {
		t.Fatal(e)
	}
	f.Wait()
	if p, _ := open(t, dir, "ok").Pending(); len(p) != 1 {
		t.Error("自分の場所を使えない", p)
	}
}

// 前の巡回の分を確認して入れても、後の巡回の結果は変わらない。
func TestApprovalIsNotCountedInLatestRun(t *testing.T) {
	ctx := context.Background()
	f := open(t, t.TempDir(), "ok")
	for range 2 {
		if e := f.Start(ctx, false); e != nil {
			t.Fatal(e)
		}
		f.Wait()
	}
	p, _ := f.Pending()
	if added, _, e := f.Resolve(ctx, []string{Version(p[0])}, nil); e != nil || added != 1 {
		t.Fatal(added, e)
	}
	if _, last, _ := f.Status(); last.Ingested != 0 {
		t.Fatalf("%+v", last)
	}
}

// 巡回の途中で一度でも確認ありにしたら、終わる前に自動へ戻しても、その回は確認を待つ。
func TestBriefReviewDuringRunIsRemembered(t *testing.T) {
	for _, switched := range []bool{true, false} {
		f := open(t, t.TempDir(), "auto")
		f.set.AutoIngest = true
		if e := f.Start(context.Background(), false); e != nil {
			t.Fatal(e)
		}
		if switched {
			manual := f.set
			manual.AutoIngest = false
			f.Changed(manual) // 保存の直後に呼ばれる。続けて自動へ戻し、巡回は止めない
		}
		f.Changed(f.set)
		f.Reschedule()
		f.Wait()
		if p, _ := f.Pending(); (len(p) == 1) != switched || (len(f.got) == 0) != switched {
			t.Fatal(switched, p, f.got)
		}
	}
}

// 巡回の開始、確認、状態の表示が重なっても、止まったり壊れたりしない（-raceで読み書きの競合も見る）。
func TestStartResolveAndStatusOverlap(t *testing.T) {
	f := open(t, t.TempDir(), "ok")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, work := range []func(){
		func() { _ = f.Start(context.Background(), false) },
		func() { _, _, _ = f.Resolve(context.Background(), nil, nil) },
		func() {
			current, last, _ := f.Status()
			_, _ = json.Marshal([]*Run{current, last})
		},
		f.Reschedule,
	} {
		wg.Go(func() {
			for ctx.Err() == nil {
				work()
			}
		})
	}
	done := make(chan struct{})
	go func() { defer close(done); wg.Wait(); f.Wait() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("開始と確認が、互いに待ち続けている")
	}
}

func TestAutoIngestFailureStopAndCrash(t *testing.T) {
	ctx := context.Background()
	f := open(t, t.TempDir(), "auto")
	f.set.AutoIngest = true
	_ = f.Start(ctx, false)
	f.Wait()
	if _, last, _ := f.Status(); last.Ingested != 1 || len(f.got) != 1 {
		t.Fatalf("%+v", last)
	}
	f.broken = true
	_ = f.Start(ctx, false)
	f.Wait()
	if p, _ := f.Pending(); len(p) != 1 {
		t.Fatal("入れられなかった分が消えた")
	}

	dir := t.TempDir()
	f = open(t, dir, "bad")
	_ = f.Start(ctx, false)
	f.Wait()
	if _, last, _ := f.Status(); last.Result != ResultFailed || !strings.Contains(last.Error, "分類サービス") {
		t.Fatalf("%+v", last)
	}
	if p, _ := f.Pending(); len(p) != 1 {
		t.Fatal("失敗の前に集めた分が消えた")
	}

	f = open(t, t.TempDir(), "hang")
	_ = f.Start(ctx, false)
	// fwsdが落ちた場合に備え、動いている途中の状態を写しておく。
	time.Sleep(200 * time.Millisecond)
	crashed := t.TempDir()
	if e := os.CopyFS(crashed, os.DirFS(f.Dir)); e != nil {
		t.Fatal(e)
	}
	start := time.Now()
	f.Stop()
	f.Wait()
	if _, last, _ := f.Status(); last.Result != ResultStopped || time.Since(start) > 3*time.Second {
		t.Fatalf("%+v", last)
	}
	again := open(t, crashed, "ok")
	if _, last, _ := again.Status(); last.Result != ResultInterrupted {
		t.Fatalf("%+v", last)
	}
	if p, _ := again.Pending(); len(p) != 1 {
		t.Fatal("途中で止まった分が消えた")
	}
}

func TestScheduleCatchesUpOnce(t *testing.T) {
	dir := t.TempDir()
	f := open(t, dir, "ok")
	f.set.Scheduled, f.set.DailyAt, f.set.TimeZone = true, time.Now().UTC().Add(-time.Hour).Format("15:04"), "UTC"
	f.state.Checked = time.Now().Add(-72 * time.Hour) // 3日分を逃した
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.Loop(ctx) }()
	count := 0
	var seen time.Time
	for range 60 {
		time.Sleep(20 * time.Millisecond)
		if _, last, _ := f.Status(); last != nil && !last.Started.Equal(seen) {
			seen = last.Started
			count++
			if !last.Scheduled {
				t.Error("予定の巡回と記録されない")
			}
		}
	}
	cancel()
	<-done
	if count != 1 {
		t.Fatalf("%d回動いた", count)
	}
	if _, _, next := f.Status(); time.Until(next) < 22*time.Hour {
		t.Fatal(next)
	}
	// 予定を入れたばかりの日に、過ぎた時刻の分は動かさない。
	f = open(t, t.TempDir(), "ok")
	f.Reschedule()
	f.set.Scheduled, f.set.DailyAt, f.set.TimeZone = true, time.Now().UTC().Add(-time.Hour).Format("15:04"), "UTC"
	if _, _, next := f.Status(); time.Until(next) < 22*time.Hour {
		t.Fatal(next)
	}
}

func TestKeysStayOnDisk(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "secret-env")
	f := open(t, t.TempDir(), "env")
	if f.Keys.Source("openai") != KeyEnv || f.Keys.Set("../x", "a") == nil || f.Keys.Set("jev", "a b") == nil {
		t.Fatal("キーの検査が誤り")
	}
	if e := f.Keys.Set("jev", " secret-file \n"); e != nil {
		t.Fatal(e)
	}
	path := f.Keys.Path("jev")
	if i, e := os.Stat(path); e != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Fatal(i, e)
	}
	f.set.Provider = "jev"
	if e := f.Start(context.Background(), false); e != nil {
		t.Fatal(e)
	}
	f.Wait()
	_, last, _ := f.Status()
	cfg, _ := os.ReadFile(filepath.Join(f.Dir, "crawl.yaml"))
	state, _ := json.Marshal(last)
	if last.Result != ResultOK || strings.Contains(string(cfg)+string(state), "secret") || !strings.Contains(string(cfg), path) {
		t.Fatalf("使わない鍵を渡したか、設定に鍵を書いた: %s %s", state, cfg)
	}
	f.set.Provider = "gemini"
	if e := f.Start(context.Background(), false); !errors.Is(e, ErrNoKey) {
		t.Fatal(e)
	}
	if e := f.Keys.Delete("jev"); e != nil || f.Keys.Source("jev") != KeyNone {
		t.Fatal(e)
	}
}
