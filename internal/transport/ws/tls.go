package ws

import (
	"bytes"
	"crypto/tls"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

// certificateFilesは、外部のACMEクライアントが更新した証明書を再起動なしで読み込む。
// 証明書と鍵の置き換えは同時ではないため、組が一致しない間や読めない間は直前の証明書を使い続ける。
type certificateFiles struct {
	certPath, keyPath string
	now               func() time.Time

	mu              sync.Mutex
	next            time.Time
	certPEM, keyPEM []byte
	cert            *tls.Certificate
	failure         string
	failedSince     time.Time
	nextFailureLog  time.Time
}

func newCertificateFiles(certPath, keyPath string) (*certificateFiles, error) {
	f := &certificateFiles{certPath: certPath, keyPath: keyPath, now: time.Now}
	if _, e := f.load(); e != nil {
		return nil, e
	}
	f.next = f.now().Add(config.CertificateReloadInterval)
	return f, nil
}

// loadは内容が変わった場合だけ組を検証して差し替え、差し替えたかを返す。
func (f *certificateFiles) load() (bool, error) {
	certPEM, e := os.ReadFile(f.certPath)
	if e != nil {
		return false, e
	}
	keyPEM, e := os.ReadFile(f.keyPath)
	if e != nil {
		return false, e
	}
	if f.cert != nil && bytes.Equal(certPEM, f.certPEM) && bytes.Equal(keyPEM, f.keyPEM) {
		return false, nil
	}
	cert, e := tls.X509KeyPair(certPEM, keyPEM)
	if e != nil {
		return false, e
	}
	f.certPEM, f.keyPEM, f.cert = certPEM, keyPEM, &cert
	return true, nil
}
func (f *certificateFiles) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if now := f.now(); !now.Before(f.next) {
		f.reload(now)
	}
	return f.cert, nil
}

// reloadはf.muを保持して呼ぶ。同じ失敗のログは間引く。
func (f *certificateFiles) reload(now time.Time) {
	f.next = now.Add(config.CertificateReloadInterval)
	changed, e := f.load()
	if e != nil {
		if f.failure == "" {
			f.failedSince = now
		}
		if e.Error() != f.failure || !now.Before(f.nextFailureLog) {
			f.nextFailureLog = now.Add(config.AlertLogInterval)
			slog.Warn("TLS証明書の再読み込みに失敗。直前の証明書を継続", "error", e, "peer_id", "", "query_id", "", "hops_remaining", 0)
		}
		f.failure = e.Error()
		return
	}
	f.failure, f.failedSince = "", time.Time{}
	if changed {
		slog.Info("TLS証明書を再読み込み", "not_after", f.cert.Leaf.NotAfter, "peer_id", "", "query_id", "", "hops_remaining", 0)
	}
}

// statusは、接続が来ない間も更新に気付けるよう、ファイルを確認してから状態を返す。
func (f *certificateFiles) status(check bool) transport.CertificateStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	if check {
		f.reload(f.now())
	}
	return transport.CertificateStatus{NotBefore: f.cert.Leaf.NotBefore, NotAfter: f.cert.Leaf.NotAfter, ReloadError: f.failure, ReloadFailedSince: f.failedSince}
}

// Certificateは自分で終端するTLS証明書の状態を返す。証明書を使わない、または待ち受け前ならok=false。
// check=trueなら先にファイルの更新を確認する。
func (t *Transport) Certificate(check bool) (status transport.CertificateStatus, ok bool) {
	t.mu.Lock()
	files := t.certificates
	t.mu.Unlock()
	if files == nil {
		return status, false
	}
	return files.status(check), true
}
