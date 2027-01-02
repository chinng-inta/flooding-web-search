package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/chinng-inta/flooding-web-search/internal/atomicfile"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/relays"
)

// startは、設定の作成、fwsdの起動、画面を開くところまでを1回で行う。配布物の起動ファイルが使う。
func start(f *flag.FlagSet, args []string) error {
	dir := f.String("dir", "", "設定とデータの置き場所。省略するとOSごとの決まった場所")
	noBrowser := f.Bool("no-browser", false, "ブラウザーを開かず、リンクだけを表示する")
	if e := f.Parse(args); e != nil {
		return e
	}
	home, e := dataDir(*dir)
	if e != nil {
		return e
	}
	path, created, c, e := openDir(home)
	if e != nil {
		return e
	}
	open := func() error {
		link, e := uiLink(c, path)
		if e != nil {
			return e
		}
		showLink(link, *noBrowser)
		return nil
	}
	// 2回目に開いたときは、動いているfwsdの画面を開くだけにする。
	if open() == nil {
		fmt.Println("すでに動いています。\nAlready running.")
		return nil
	}
	for _, p := range []struct{ name, address string }{{"api_listen", c.APIListen}, {"ui.listen", c.UI.Listen}} {
		if p.address == "" {
			return fmt.Errorf("%sに%sがありません。画面を開けないため、起動しません", path, p.name)
		}
		// 0は空いている番号をOSに選ばせる指定で、選ばれた番号がここからは分からない。
		if _, port, e := net.SplitHostPort(p.address); e == nil {
			if n, e := net.LookupPort("tcp", port); e == nil && n == 0 {
				return fmt.Errorf("%sの%sの番号が0です。1〜65535のどれかに決めてください\nSet a fixed port (1-65535) for %s in %s", path, p.name, p.name, path)
			}
		}
		l, e := net.Listen("tcp", p.address)
		if e != nil {
			return fmt.Errorf("%sを使えません。他のソフトが使っている場合は、そのソフトを閉じるか、%sの%sの番号を変えてください\n%s is not available. Close the program that uses it, or change %s in %s: %w", p.address, path, p.name, p.address, p.name, path, e)
		}
		l.Close()
	}
	if created {
		fmt.Printf("設定を作りました。\nCreated the settings file.\n  %s\n", path)
	}
	fmt.Println("起動しています。初回は日本語の辞書（約12MB）を取得します。\nStarting. The first start downloads a Japanese dictionary (about 12 MB).")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	d, e := launch(home, path)
	if e != nil {
		return e
	}
	defer d.stop()
	ticker := time.NewTicker(config.StartPollInterval)
	defer ticker.Stop()
	var answered time.Time // APIが受け付けを始めたのに、画面のリンクを作れない状態が始まった時刻
	for ready := false; !ready; {
		select {
		case <-ctx.Done():
			return nil
		case <-d.done:
			return d.failure()
		case <-ticker.C:
			e := open()
			if ready = e == nil; ready || !answers(c.APIListen) {
				continue // まだ起動中。辞書の取得には時間がかかるので、期限は決めない
			}
			if answered.IsZero() {
				answered = time.Now()
			} else if time.Since(answered) > config.StartLinkTimeout {
				return fmt.Errorf("fwsdは動きましたが、画面を開けないため止めます。ログ: %s\nfwsd is running but the page could not be opened, so it will stop: %w", d.log, e)
			}
		}
	}
	fmt.Println("\n動いています。このウィンドウを閉じるか、Ctrl+Cを押すと止まります。\n画面を開き直すときは、ここでEnterを押してください。\nRunning. Close this window or press Ctrl+C to stop.\nPress Enter here to open the page again.")
	enter := make(chan struct{})
	go func() {
		for in := bufio.NewScanner(os.Stdin); in.Scan(); {
			enter <- struct{}{}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			fmt.Println("止めています。\nStopping.")
			return nil
		case <-d.done:
			return d.failure()
		case <-enter:
			if e := open(); e != nil {
				fmt.Fprintln(os.Stderr, e)
			}
		}
	}
}

func answers(address string) bool {
	c, e := net.DialTimeout("tcp", address, config.StartPollInterval)
	if e != nil {
		return false
	}
	c.Close()
	return true
}

// openDirは、設定を用意し、その場所へ移ってから読む。
// 設定の相対パスを、同じ場所で動かすfwsdと同じ基準で読むため。違うと、合言葉のファイルを見つけられない。
func openDir(home string) (path string, created bool, c config.Config, e error) {
	if path, created, e = prepareConfig(home); e != nil {
		return
	}
	if e = os.Chdir(home); e != nil {
		return
	}
	if c, e = config.Load(path); e == nil {
		e = c.CheckPaths(path, logPaths(home)...) // ログの入れ替えで、鍵などを上書きしない
	}
	if e != nil {
		e = fmt.Errorf("%s: %w", path, e)
	}
	return
}

// dataDirは、新しい版に入れ替えても鍵と索引が残るよう、実行ファイルとは別の場所を返す。
func dataDir(dir string) (string, error) {
	if dir != "" {
		return filepath.Abs(dir)
	}
	var base string
	var e error
	switch runtime.GOOS {
	case "windows":
		base, e = os.UserCacheDir() // %LocalAppData%。索引を他のPCへ同期させない
	case "darwin":
		base, e = os.UserConfigDir()
	default:
		if base = os.Getenv("XDG_DATA_HOME"); !filepath.IsAbs(base) {
			base, e = os.UserHomeDir()
			base = filepath.Join(base, ".local", "share")
		}
	}
	if e != nil {
		return "", fmt.Errorf("設定の置き場所が分かりません。-dirで指定してください: %w", e)
	}
	return filepath.Join(base, "flooding-web-search"), nil
}

// prepareConfigは、設定がなければ検索専用の設定を作る。すでにある設定には触れない。
func prepareConfig(dir string) (path string, created bool, e error) {
	path = filepath.Join(dir, "config.yaml")
	if _, e = os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		return path, false, e
	}
	if e = os.MkdirAll(dir, 0o700); e != nil {
		return path, false, e
	}
	api, e := freePort(8080, 0)
	if e != nil {
		return path, false, e
	}
	screen, e := freePort(8081, api)
	if e != nil {
		return path, false, e
	}
	type peer struct {
		URL      string `yaml:"url"`
		PeerID   string `yaml:"peer_id"`
		AuthMode string `yaml:"auth_mode"`
	}
	var peers []peer
	for _, r := range relays.All() {
		peers = append(peers, peer{r.URL, r.PeerID, r.AuthMode})
	}
	// 絶対パスにして、どこから実行したコマンドでも同じ鍵と索引を使えるようにする。
	raw, e := yaml.Marshal(struct {
		Public    bool              `yaml:"public"`
		Serve     bool              `yaml:"serve"`
		APIListen string            `yaml:"api_listen"`
		UI        map[string]string `yaml:"ui"`
		KeyPath   string            `yaml:"key_path"`
		IndexPath string            `yaml:"index_path"`
		Peers     []peer            `yaml:"peers"`
	}{
		APIListen: loopback(api), UI: map[string]string{"listen": loopback(screen)},
		KeyPath: filepath.Join(dir, "data", "identity.key"), IndexPath: filepath.Join(dir, "data", "index-v3"), Peers: peers,
	})
	if e != nil {
		return path, false, e
	}
	// 書きかけの設定を残さないよう、別名で書いてから置き換える。
	raw = append([]byte("# fws startが作った設定。検索だけを行い、自分のPCからは何も公開しない。説明はdocs/getting-started.md。\n"), raw...)
	return path, true, atomicfile.Write(path, raw)
}

func loopback(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }

// freePortは、firstから順に、空いている番号を返す。exceptは使わない。
func freePort(first, except int) (int, error) {
	for port := first; port < first+config.StartPortTries; port++ {
		if port == except {
			continue
		}
		if l, e := net.Listen("tcp", loopback(port)); e == nil {
			l.Close()
			return port, nil
		}
	}
	return 0, fmt.Errorf("%d番から%d個の番号が、すべて使われています", first, config.StartPortTries)
}

func showLink(link string, noBrowser bool) {
	if !noBrowser && openBrowser(link) == nil {
		fmt.Printf("\nブラウザーで画面を開きました。開かないときは、次のリンクを%d分以内に開いてください。\nOpened the page in your browser. If it did not open, use this link within %d minutes.\n", int(config.UILinkTimeout.Minutes()), int(config.UILinkTimeout.Minutes()))
	} else {
		linkNotice()
	}
	fmt.Println(link)
}

// openBrowserは、OSの既定のブラウザーで開く。表示する先は、自分のPCの画面に限る。
func openBrowser(link string) error {
	u, e := url.Parse(link)
	if e != nil {
		return e
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme != "http" || ip == nil || !ip.IsLoopback() {
		return errors.New("画面のリンクではありません")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", link)
	case "darwin":
		cmd = exec.Command("open", link)
	default:
		cmd = exec.Command("xdg-open", link)
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// daemonは、startが動かしているfwsd。標準入力を閉じると、進行中の処理を終えてから止まる。
type daemon struct {
	stdin io.Closer
	log   string
	done  chan struct{}
}

// logPathsは、fwsdのログと、その1つ前のログの場所を返す。
func logPaths(dir string) []string {
	log := filepath.Join(dir, "fws-start.log")
	return []string{log, log + ".old"}
}

func launch(dir, path string) (*daemon, error) {
	self, e := os.Executable()
	if e != nil {
		return nil, e
	}
	name := "fwsd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	logs := logPaths(dir)
	d := &daemon{log: logs[0], done: make(chan struct{})}
	// 直前の1回分だけを残し、ログが増え続けないようにする。
	_ = os.Rename(logs[0], logs[1])
	out, e := os.OpenFile(d.log, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if e != nil {
		return nil, e
	}
	defer out.Close()
	cmd := exec.Command(filepath.Join(filepath.Dir(self), name), "-config", path, "-until-stdin-closes")
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, out, out
	if d.stdin, e = cmd.StdinPipe(); e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, fmt.Errorf("fwsdを起動できません。配布物をすべて展開してから実行してください\nCould not start fwsd. Extract all files first: %w", e)
	}
	go func() { defer close(d.done); _ = cmd.Wait() }()
	return d, nil
}

func (d *daemon) stop() { d.stdin.Close(); <-d.done }

// failureは、fwsdが自分から止まった理由を、ログの最後の行で伝える。
func (d *daemon) failure() error {
	last := ""
	if raw, e := os.ReadFile(d.log); e == nil {
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		last = lines[len(lines)-1]
	}
	return fmt.Errorf("fwsdが止まりました。ログ: %s\nfwsd stopped. See the log above.\n%s", d.log, last)
}
