// Package crawljobは、画面で決めた巡回を、fws crawlを別のプロセスで動かして行う（ADR-0022）。
// 巡回が壊れても止まっても、fwsdの検索には影響しない。
package crawljob

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/chinng-inta/flooding-web-search/internal/atomicfile"
	"github.com/chinng-inta/flooding-web-search/internal/classifier"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/settings"
	"github.com/chinng-inta/flooding-web-search/internal/urlnorm"
)

var (
	ErrRunning     = errors.New("巡回は、すでに動いています")
	ErrNotSet      = errors.New("巡回の設定がありません")
	ErrForeign     = errors.New("巡回の作業場所に、fwsdが作っていないファイルがあります。中を確かめ、フォルダーを別の場所に移すか、名前を変えてください")
	ErrPendingFull = errors.New("確認待ちのページが多すぎます。先に確認してください")
	ErrNoKey       = errors.New("分類サービスのAPIキーがありません")
	ErrChanged     = errors.New("確認待ちの一覧が変わりました。もう一度確認してください")
)

// 結果の種類。
const (
	ResultOK          = "ok"
	ResultFailed      = "failed"
	ResultStopped     = "stopped"
	ResultInterrupted = "interrupted" // fwsdが途中で止まった
)

// Runは1回の巡回の結果。
type Run struct {
	Started   time.Time      `json:"started_at"`
	Finished  time.Time      `json:"finished_at,omitzero"`
	Scheduled bool           `json:"scheduled"`
	Result    string         `json:"result,omitempty"`
	Error     string         `json:"error,omitempty"`
	Fetched   int            `json:"fetched"`
	Records   int            `json:"records"`
	Failed    int            `json:"failed"` // 取得をやめたサイトの数
	Skipped   map[string]int `json:"skipped"`
	Excluded  int            `json:"excluded"` // 除外リストで外した件数
	Ingested  int            `json:"ingested"` // 確認を待たずに索引に入れた件数
}

// savedは、再起動をまたいで覚える内容。
type saved struct {
	Last *Run `json:"last,omitempty"`
	// Checkedは、ここまでの予定を済ませた時刻。これより後の予定を逃していたら、1回だけ動かす。
	Checked time.Time `json:"checked_at,omitzero"`
}

// Ingestは除外リストを通して索引に入れ、入れた件数と外した件数を返す。
type Ingest func(context.Context, []record.Record) (added, excluded int, err error)

// Filterは除外リストに載るものを外す。
type Filter func([]record.Record) (kept []record.Record, excluded int)

type Runner struct {
	Dir      string
	Bin      string // fwsの場所
	Keys     Keys
	Settings func() settings.Crawler
	Ingest   Ingest
	Filter   Filter

	// muとfilesは、同時に持たない。どちらかを持つ間に、もう一方を待つと、互いに待ち続けることがある。
	begin   sync.Mutex // 巡回の開始を1つずつにする。ほかの2つより先に取る
	mu      sync.Mutex // 以下を守る
	state   saved
	running *running
	wake    chan struct{}
	files   sync.Mutex   // 確認待ちのファイルを守る
	reviews atomic.Int64 // 一覧を見てから入れる設定を、保存した回数
}

type running struct {
	run     Run
	stop    context.CancelFunc
	stopped atomic.Bool
	done    chan struct{}
}

// Openは前回の記録を読む。途中で止まった巡回があれば、その結果も確認待ちに残す。
func (r *Runner) Open() error {
	r.wake = make(chan struct{}, 1)
	// 巡回のプロセスは作業場所で動くので、場所を絶対パスで渡す。
	for _, dir := range []*string{&r.Dir, &r.Keys.Dir} {
		abs, e := filepath.Abs(*dir)
		if e != nil {
			return e
		}
		*dir = abs
	}
	// 記録がないときや壊れているときも、集めた分は確認待ちに移す。
	// 移せなくても検索は止めない。次の巡回を始める前に、もう一度移す。
	// ほかの用途のフォルダーなら、読みも書きもしない。更新しただけで、前からあるファイルを消さないため。
	if mine, e := r.owned(); !mine {
		if e != nil {
			slog.Warn("画面の巡回は使えない", "error", e, "path", r.Dir, "peer_id", "", "query_id", "", "hops_remaining", 0)
		}
		return nil
	}
	kept, excluded, lost := r.reclaim()
	if lost != nil {
		slog.Warn("前の巡回で集めた分を確認待ちに移せない", "error", lost, "peer_id", "", "query_id", "", "hops_remaining", 0)
	}
	raw, e := os.ReadFile(r.file("state.json"))
	if errors.Is(e, fs.ErrNotExist) {
		return nil
	}
	if e == nil {
		e = json.Unmarshal(raw, &r.state)
	}
	if e != nil {
		// 結果の表示と予定の記録だけなので、検索は止めずに作り直す。
		slog.Warn("巡回の記録を読めないため、空で開始", "error", e, "peer_id", "", "query_id", "", "hops_remaining", 0)
		r.state = saved{}
		return nil
	}
	if l := r.state.Last; l != nil && l.Result == "" {
		l.Result, l.Finished = ResultInterrupted, time.Now().UTC()
		l.Records, l.Excluded = kept+excluded, excluded
		if lost != nil {
			l.Error = clip(lost.Error())
		}
		return r.persist()
	}
	return nil
}

func (r *Runner) file(name string) string { return filepath.Join(r.Dir, name) }

// ownerFileは、作業場所をfwsdが作った印。これがない場所のファイルは、読まず、変えず、消さない。
const ownerFile = ".fwsd-crawler"

// ownedは、作業場所に印があるかを返す。印がないのに、ほかのファイルがあればErrForeignも返す。
func (r *Runner) owned() (bool, error) {
	entries, e := os.ReadDir(r.Dir)
	if errors.Is(e, fs.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if slices.ContainsFunc(entries, func(f fs.DirEntry) bool { return f.Name() == ownerFile }) {
		return true, nil
	}
	if len(entries) > 0 {
		return false, ErrForeign
	}
	return false, nil
}

// claimは、作業場所に書く前に呼ぶ。空の場所にだけ印を付ける。
func (r *Runner) claim() error {
	if mine, e := r.owned(); mine || e != nil {
		return e
	}
	if e := os.MkdirAll(r.Dir, 0o700); e != nil {
		return e
	}
	f, e := os.OpenFile(r.file(ownerFile), os.O_CREATE|os.O_WRONLY, 0o600)
	if e != nil {
		return e
	}
	return f.Close()
}

// writeは作業場所のファイルを置き換える。
func (r *Runner) write(name string, raw []byte) error {
	if e := r.claim(); e != nil {
		return e
	}
	return atomicfile.Write(r.file(name), raw)
}

// recordsは作業場所のページの一覧を読む。自分の場所でなければ、何もないものとして扱う。
func (r *Runner) records(name string) ([]record.Record, error) {
	if mine, e := r.owned(); !mine {
		if errors.Is(e, ErrForeign) {
			e = nil
		}
		return nil, e
	}
	return readRecords(r.file(name))
}

// persistはr.muを持つか、まだ共有していないときに呼ぶ。
func (r *Runner) persist() error {
	raw, e := json.Marshal(r.state)
	if e != nil {
		return e
	}
	return r.write("state.json", raw)
}

// Statusは今の状態を返す。currentは動いていなければnil。
func (r *Runner) Status() (current, last *Run, next time.Time) {
	s := r.Settings()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running != nil {
		c := r.running.run
		c.Skipped = maps.Clone(c.Skipped)
		current = &c
	}
	if r.state.Last != nil && r.state.Last.Result != "" {
		l := *r.state.Last
		l.Skipped = maps.Clone(l.Skipped)
		last = &l
	}
	if s.Scheduled {
		next, _ = s.Next(r.checked())
		if now := time.Now(); next.Before(now) {
			next = now
		}
	}
	return
}

func (r *Runner) checked() time.Time {
	if r.state.Checked.IsZero() {
		return time.Now()
	}
	return r.state.Checked
}

// Changedは、設定を保存した直後に、保存の順番どおりに呼ぶ。
// 巡回の途中で確認ありにしたことを、終わる前に自動へ戻しても忘れないため。
func (r *Runner) Changed(s settings.Crawler) {
	if !s.AutoIngest {
		r.reviews.Add(1)
	}
}

// Rescheduleは設定を変えたときに呼ぶ。変える前の時刻を、逃した予定として扱わない。
// 戻った後は、変える前の設定で索引に入れることはない。
func (r *Runner) Reschedule() {
	r.files.Lock()   // 前の設定で索引に入れている途中なら、終わるのを待つ
	r.files.Unlock() //nolint:staticcheck
	r.mu.Lock()
	r.state.Checked = time.Now().UTC()
	if e := r.persist(); e != nil {
		slog.Warn("巡回の記録の保存に失敗", "error", e, "peer_id", "", "query_id", "", "hops_remaining", 0)
	}
	r.mu.Unlock()
	r.nudge()
}

func (r *Runner) nudge() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Loopはctxが終わるまで、毎日の予定を動かす。動いている巡回を止めてから戻る。
func (r *Runner) Loop(ctx context.Context) {
	for ctx.Err() == nil {
		wait := config.CrawlCheckEvery // 時計の変更やPCの休止に気付けるよう、長くは待たない
		if s := r.Settings(); s.Scheduled {
			r.mu.Lock()
			if r.state.Checked.IsZero() {
				r.state.Checked = time.Now().UTC()
				_ = r.persist()
			}
			next, e := s.Next(r.checked())
			if now := time.Now(); e == nil && !next.After(now) {
				r.state.Checked = now.UTC()
				r.mu.Unlock()
				if e := r.Start(ctx, true); e != nil && !errors.Is(e, ErrRunning) {
					r.fail(e)
				}
				continue
			} else if e == nil {
				wait = min(wait, next.Sub(now))
			}
			r.mu.Unlock()
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-r.wake:
		case <-t.C:
		}
		t.Stop()
	}
	r.Stop()
	r.Wait()
}

// failは、予定の巡回を始められなかったことを残す。
func (r *Runner) fail(e error) {
	now := time.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.Last = &Run{Started: now, Finished: now, Scheduled: true, Result: ResultFailed, Error: e.Error(), Skipped: map[string]int{}}
	_ = r.persist()
	slog.Warn("予定の巡回を始められない", "error", e, "peer_id", "", "query_id", "", "hops_remaining", 0)
}

// Startは巡回を1つ始め、終わりを待たずに戻る。ctxが終わると巡回も止まる。
func (r *Runner) Start(ctx context.Context, scheduled bool) error {
	reviews := r.reviews.Load() // 設定より先に読み、間に変わった分も数える
	s := r.Settings()
	if !s.Configured() {
		return ErrNotSet
	}
	if s.Provider != "" && s.Provider != "none" && r.Keys.Source(s.Provider) == KeyNone {
		return ErrNoKey
	}
	c, e := s.Config(r.file("web.db"), r.Keys.Path(s.Provider))
	if e != nil {
		return e
	}
	r.begin.Lock()
	defer r.begin.Unlock()
	r.mu.Lock()
	busy := r.running != nil
	r.mu.Unlock()
	if busy {
		return ErrRunning
	}
	if e := r.claim(); e != nil {
		return e
	}
	// 前の巡回の書き出しが残っていれば、確認待ちに移す。残したまま始めると、上書きで消えるか、今回の分に混ざって確認なしで入る。
	if _, _, e := r.reclaim(); e != nil {
		return fmt.Errorf("前の巡回で集めた分を確認待ちに移せないため、始めません: %w", e)
	}
	// 自動で入れる設定でも、途中で止めた分と、索引に書けなかった分が確認待ちに残る。
	pending, e := r.Pending()
	if e != nil {
		return e
	}
	if len(pending) >= config.MaxPendingRecords {
		return ErrPendingFull
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return e // 停止処理が始まってからは動かさない
	}
	if r.running != nil {
		return ErrRunning
	}
	raw, e := yaml.Marshal(c)
	if e != nil {
		return e
	}
	if e = r.write("crawl.yaml", raw); e != nil {
		return e
	}
	runCtx, cancel := context.WithCancel(ctx)
	job := &running{run: Run{Started: time.Now().UTC(), Scheduled: scheduled, Skipped: map[string]int{}}, stop: cancel, done: make(chan struct{})}
	started := job.run
	r.state.Last = &started
	if e = r.persist(); e != nil {
		cancel()
		return e
	}
	r.running = job
	go func() {
		defer close(job.done)
		defer cancel()
		run, crawlErr := r.execute(runCtx, s, job.run)
		// 途中で止めても、それまでに集めた分は残す。止めた人の意図に反して公開しないよう、確認待ちに入れる。
		halted := func() bool { return job.stopped.Load() || ctx.Err() != nil }
		kept, excluded, e := r.absorb()
		if e == nil {
			run.Excluded = excluded
			if s.AutoIngest && len(kept) > 0 {
				var more int
				run.Ingested, more, e = r.ingestNow(context.WithoutCancel(ctx), kept, func() bool { return halted() || r.reviews.Load() != reviews })
				run.Excluded += more
			} else {
				e = r.addPending(kept)
			}
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		run.Finished, run.Result = time.Now().UTC(), ResultOK
		switch {
		case halted():
			run.Result = ResultStopped
		case crawlErr != nil:
			run.Result, run.Error = ResultFailed, crawlErr.Error()
		}
		if e != nil {
			run.Result, run.Error = ResultFailed, e.Error()
		}
		r.state.Last, r.running = &run, nil
		if e := r.persist(); e != nil {
			slog.Warn("巡回の記録の保存に失敗", "error", e, "peer_id", "", "query_id", "", "hops_remaining", 0)
		}
		slog.Info("巡回を終了", "result", run.Result, "fetched", run.Fetched, "records", run.Records, "excluded", run.Excluded, "ingested", run.Ingested, "error", run.Error, "peer_id", "", "query_id", "", "hops_remaining", 0)
	}()
	return nil
}

// Stopは動いている巡回に中止を頼む。
func (r *Runner) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running != nil {
		r.running.stopped.Store(true)
		r.running.stop()
	}
}

// Waitは動いている巡回が終わるまで待つ。
func (r *Runner) Wait() {
	r.mu.Lock()
	job := r.running
	r.mu.Unlock()
	if job != nil {
		<-job.done
	}
}

// FindBinaryは、fwsdと同じ場所か、PATHにあるfwsを返す。
func FindBinary() string {
	name := "fws"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if self, e := os.Executable(); e == nil {
		path := filepath.Join(filepath.Dir(self), name)
		if _, e := os.Stat(path); e == nil {
			return path
		}
	}
	return name
}

// environmentは、巡回に要る変数だけを渡す。使わないサービスの鍵は渡さない。
func environment(provider string) []string {
	out := []string{}
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(name) {
		case "PATH", "HOME", "TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "USERPROFILE", "SSL_CERT_FILE", "SSL_CERT_DIR", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY":
			out = append(out, pair)
		default:
			if name == classifier.KeyEnv(provider) && name != "" {
				out = append(out, pair)
			}
		}
	}
	return out
}

func (r *Runner) execute(ctx context.Context, s settings.Crawler, run Run) (Run, error) {
	run.Skipped = map[string]int{} // 途中の状態を見せているrunと、集計先を分ける
	cmd := exec.Command(r.Bin, "crawl", "-config", r.file("crawl.yaml"), "-out", r.file("output.jsonl"), "-until-stdin-closes")
	cmd.Env, cmd.Dir = environment(s.Provider), r.Dir
	stdin, e := cmd.StdinPipe()
	if e != nil {
		return run, e
	}
	stderr := &tail{limit: 256 << 10}
	cmd.Stderr = stderr
	if e = cmd.Start(); e != nil {
		return run, fmt.Errorf("fwsを起動できません: %w", e)
	}
	finished := make(chan struct{})
	go func() {
		select {
		case <-finished:
			return
		case <-ctx.Done():
		}
		_ = stdin.Close()
		select {
		case <-finished:
		case <-time.After(config.CrawlStopTimeout):
			_ = cmd.Process.Kill()
		}
	}()
	e = cmd.Wait()
	close(finished)
	message := ""
	lines := bufio.NewScanner(bytes.NewReader(stderr.b))
	lines.Buffer(nil, stderr.limit+1)
	for lines.Scan() {
		// sitesではサイトごとに1行、webでは全体で1行の結果が出る。
		var line struct {
			Fetched int            `json:"fetched"`
			Records int            `json:"records"`
			Failed  int            `json:"failed"`
			Skipped map[string]int `json:"skipped"`
			Error   string         `json:"error"`
			Entry   string         `json:"wikipedia_error"`
		}
		if json.Unmarshal(lines.Bytes(), &line) != nil {
			message = lines.Text()
			continue
		}
		run.Fetched += line.Fetched
		run.Records += line.Records
		run.Failed += line.Failed
		for k, n := range line.Skipped {
			run.Skipped[k] += n
		}
		if line.Error != "" {
			run.Failed++
			run.Error = line.Error
		}
		if line.Entry != "" {
			run.Error = line.Entry
		}
	}
	run.Error = clip(run.Error)
	if e != nil {
		if message == "" {
			message = e.Error()
		}
		return run, errors.New(clip(message))
	}
	return run, nil
}

func clip(s string) string {
	if r := []rune(s); len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return s
}

// tailは、最後のlimitバイトだけを覚える。
type tail struct {
	limit int
	b     []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if extra := len(t.b) - t.limit; extra > 0 {
		t.b = append(t.b[:0], t.b[extra:]...)
	}
	return len(p), nil
}

// reclaimは、前の巡回が残した書き出しを確認待ちに移し、移した件数と除外した件数を返す。巡回が動いていないときに呼ぶ。
func (r *Runner) reclaim() (kept, excluded int, err error) {
	if _, e := os.Stat(r.file("output.jsonl")); errors.Is(e, fs.ErrNotExist) {
		return 0, 0, nil
	}
	recs, excluded, e := r.absorb()
	if e != nil {
		return 0, 0, e
	}
	return len(recs), excluded, r.addPending(recs)
}

// absorbは、巡回の書き出しを読み、除外リストに載るものを外す。途中で切れた最後の行は捨てる。
func (r *Runner) absorb() ([]record.Record, int, error) {
	recs, e := r.records("output.jsonl")
	if e != nil || len(recs) == 0 {
		return nil, 0, e
	}
	kept, excluded := r.Filter(recs)
	return kept, excluded, nil
}

func readRecords(path string) ([]record.Record, error) {
	f, e := os.Open(path)
	if errors.Is(e, fs.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	out := []record.Record{}
	b := bufio.NewReader(f)
	for {
		line, e := b.ReadBytes('\n')
		var v record.Record
		if len(line) > 0 && json.Unmarshal(line, &v) == nil && v.Validate() == nil {
			out = append(out, v)
		}
		if errors.Is(e, io.EOF) {
			return out, nil
		}
		if e != nil {
			return nil, e
		}
	}
}

// keyは、索引と同じ基準で、同じページかどうかを見分ける。
func key(v record.Record) string {
	u := v.URL
	if v.CanonicalURL != "" {
		u = v.CanonicalURL
	}
	if normalized, e := urlnorm.Normalize(u); e == nil {
		return normalized
	}
	return u
}

// withoutは、pagesと同じページを除く。
func without(recs, pages []record.Record) []record.Record {
	drop := map[string]bool{}
	for _, v := range pages {
		drop[key(v)] = true
	}
	return slices.DeleteFunc(recs, func(v record.Record) bool { return drop[key(v)] })
}

// addPendingは確認待ちに加えてから、巡回の書き出しを消す。同じページは新しいほうを残す。
func (r *Runner) addPending(recs []record.Record) error {
	r.files.Lock()
	defer r.files.Unlock()
	_, e := r.merge(recs)
	return e
}

// mergeはr.filesを持つときに呼ぶ。同じページを除いた、前からの確認待ちを返す。
func (r *Runner) merge(recs []record.Record) (rest []record.Record, e error) {
	if len(recs) > 0 {
		if rest, e = r.records("pending.jsonl"); e != nil {
			return nil, e
		}
		rest = without(rest, recs)
		if e = r.writePending(append(slices.Clone(rest), recs...)); e != nil {
			return nil, e
		}
	}
	return rest, r.clearOutput()
}

// ingestNowは、確認を待たずに索引へ入れる。同じページの古い確認待ちは、後から承認して索引を巻き戻せないよう外す。
// 途中で失敗したり止まったりしても、確認待ちには新しいほうが残る。
// 巡回の間に手動の確認へ変わっているか、reviewが真なら、索引に入れずに確認待ちに残す。
func (r *Runner) ingestNow(ctx context.Context, recs []record.Record, review func() bool) (added, excluded int, err error) {
	r.files.Lock()
	defer r.files.Unlock()
	rest, e := r.merge(recs)
	if e != nil {
		return 0, 0, e
	}
	// 設定を読んだ後にreviewを調べると、読む前に保存された分をすべて数えられる。
	if !r.Settings().AutoIngest || review() {
		return 0, 0, nil
	}
	if added, excluded, e = r.Ingest(ctx, recs); e != nil {
		return 0, 0, e
	}
	return added, excluded, r.writePending(rest)
}

func (r *Runner) clearOutput() error {
	if e := os.Remove(r.file("output.jsonl")); e != nil && !errors.Is(e, fs.ErrNotExist) {
		return e
	}
	return nil
}

func (r *Runner) writePending(recs []record.Record) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	for _, v := range recs {
		if e := enc.Encode(v); e != nil {
			return e
		}
	}
	return r.write("pending.jsonl", b.Bytes())
}

// Pendingは確認待ちのページを返す。
func (r *Runner) Pending() ([]record.Record, error) {
	r.files.Lock()
	defer r.files.Unlock()
	return r.records("pending.jsonl")
}

// Resolveは、確認したページを索引に入れるか捨て、確認待ちから外す。approveとdiscardはVersionで指す。
// 見ていないページが増えていても、それは残す。確認した後に内容が変わっていれば、何もせずErrChangedを返す。
// 確認待ちには前の巡回の分も混ざるので、巡回ごとの結果には数えない。
func (r *Runner) Resolve(ctx context.Context, approve, discard []string) (added, excluded int, err error) {
	r.files.Lock()
	defer r.files.Unlock()
	pending, e := r.records("pending.jsonl")
	if e != nil {
		return 0, 0, e
	}
	action := map[string]int{}
	for _, u := range discard {
		action[u] = 1
	}
	for _, u := range approve {
		action[u] = 2
	}
	var accepted, rest []record.Record
	for _, v := range pending {
		id := Version(v)
		switch action[id] {
		case 2:
			accepted = append(accepted, v)
		case 0:
			rest = append(rest, v)
		}
		delete(action, id)
	}
	if len(action) > 0 {
		return 0, 0, ErrChanged
	}
	if len(accepted) > 0 {
		if added, excluded, e = r.Ingest(ctx, accepted); e != nil {
			return 0, 0, e
		}
	}
	return added, excluded, r.writePending(rest)
}

// Versionは、確認待ちの1件を、見せた内容ごと指す名前。取得した時刻だけの違いは、同じ内容とみなす。
func Version(v record.Record) string {
	v.FetchedAt = time.Time{}
	raw, _ := json.Marshal(v) // 読み込んだレコードは必ず書き出せる
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
