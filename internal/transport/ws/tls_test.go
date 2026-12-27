package ws

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/coder/websocket"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	cert, e := x509.ParseCertificate(der)
	if e != nil {
		t.Fatal(e)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &testCA{cert, key, pool}
}

// issueは127.0.0.1用の証明書と鍵をPEMで返す。
func (ca *testCA) issue(t *testing.T, serial int64, notAfter time.Time) ([]byte, []byte) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(serial), NotBefore: notAfter.Add(-time.Hour), NotAfter: notAfter, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
}
func put(t *testing.T, path string, b []byte) {
	t.Helper()
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
}

func TestCertificateFilesReload(t *testing.T) {
	ca, dir := newTestCA(t), t.TempDir()
	crt, key := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	if _, e := newCertificateFiles(crt, key); e == nil {
		t.Fatal("存在しない証明書で起動")
	}
	c1, k1 := ca.issue(t, 11, time.Now().Add(time.Hour))
	c2, k2 := ca.issue(t, 12, time.Now().Add(time.Hour))
	put(t, crt, c1)
	put(t, key, k1)
	f, e := newCertificateFiles(crt, key)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	f.now = func() time.Time { return now }
	expect := func(serial int64, why string) {
		t.Helper()
		c, e := f.get(nil)
		if e != nil {
			t.Fatal(e)
		}
		if got := c.Leaf.SerialNumber.Int64(); got != serial {
			t.Fatalf("%s: serial=%d want=%d", why, got, serial)
		}
	}
	tick := func() { now = now.Add(config.CertificateReloadInterval + time.Second) }
	expect(11, "初期")
	put(t, crt, c2)
	expect(11, "確認間隔内")
	tick()
	expect(11, "証明書だけ更新され鍵と不一致")
	put(t, key, k2)
	tick()
	expect(12, "鍵も更新")
	if e := os.Remove(crt); e != nil {
		t.Fatal(e)
	}
	tick()
	expect(12, "ファイル消失")
	put(t, crt, []byte("broken"))
	tick()
	expect(12, "破損")
	put(t, crt, c1)
	put(t, key, k1)
	tick()
	expect(11, "復旧")
}

// 実際のListenで、期限切れは固定peer_idの有無によらず拒否し、更新後は同じプロセスのまま接続できる。
func TestListenServesRenewedCertificateWithoutRestart(t *testing.T) {
	ca, dir := newTestCA(t), t.TempDir()
	crt, key := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	c1, k1 := ca.issue(t, 21, time.Now().Add(-time.Minute))
	put(t, crt, c1)
	put(t, key, k1)
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := l.Addr().String()
	l.Close()
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public, cfg.Listen, cfg.TLSCert, cfg.TLSKey = true, addr, crt, key
	if e = cfg.Validate(); e != nil {
		t.Fatal(e)
	}
	relay := New(id, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- relay.Listen(ctx, addr, capture()) }()
	defer func() {
		cancel()
		relay.Close()
		if e := <-stopped; e != nil {
			t.Error(e)
		}
	}()
	clientID, _ := identity.Generate()
	client := New(clientID, config.Defaults())
	dial := func() error {
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca.pool}}
		defer transport.CloseIdleConnections()
		c, resp, e := websocket.Dial(ctx, "wss://"+addr+"/ws", &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}})
		if e != nil {
			return e
		}
		defer c.CloseNow()
		channel, e := binding(resp.TLS)
		if e != nil {
			return e
		}
		_, e = client.handshake(ctx, c, false, id.PeerID(), channel)
		return e
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if c, e := net.Dial("tcp", addr); e == nil {
			c.Close()
			break
		} else if time.Now().After(deadline) {
			t.Fatal(e)
		}
	}
	var invalid *tls.CertificateVerificationError
	if e = dial(); e == nil || !errors.As(e, &invalid) {
		t.Fatal("期限切れ証明書を拒否しない", e)
	}
	c2, k2 := ca.issue(t, 22, time.Now().Add(time.Hour))
	put(t, crt, c2)
	put(t, key, k2)
	relay.mu.Lock()
	files := relay.certificates
	relay.mu.Unlock()
	files.mu.Lock()
	files.next = time.Time{}
	files.mu.Unlock()
	if e = dial(); e != nil {
		t.Fatal("更新した証明書で接続できない", e)
	}
}

// 接続が来なくても更新と失敗に気付き、置き換え途中の失敗は復旧で消える。
func TestCertificateStatusWithoutConnections(t *testing.T) {
	ca, dir := newTestCA(t), t.TempDir()
	crt, key := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	c1, k1 := ca.issue(t, 31, time.Now().Add(time.Hour))
	c2, k2 := ca.issue(t, 32, time.Now().Add(2*time.Hour))
	put(t, crt, c1)
	put(t, key, k1)
	id, _ := identity.Generate()
	relay := New(id, config.Defaults())
	if _, ok := relay.Certificate(true); ok {
		t.Fatal("証明書がないのに状態を返した")
	}
	f, e := newCertificateFiles(crt, key)
	if e != nil {
		t.Fatal(e)
	}
	relay.certificates = f
	first, _ := relay.Certificate(false)
	put(t, crt, c2)
	if s, _ := relay.Certificate(false); s != first {
		t.Fatal("確認なしで変わった", s)
	}
	broken, ok := relay.Certificate(true)
	if !ok || broken.ReloadError == "" || broken.ReloadFailedSince.IsZero() || !broken.NotAfter.Equal(first.NotAfter) {
		t.Fatal(broken)
	}
	if again, _ := relay.Certificate(true); !again.ReloadFailedSince.Equal(broken.ReloadFailedSince) {
		t.Fatal("失敗の開始時刻が動いた")
	}
	put(t, key, k2)
	if s, _ := relay.Certificate(true); s.ReloadError != "" || !s.ReloadFailedSince.IsZero() || !s.NotAfter.After(first.NotAfter) {
		t.Fatal(s)
	}
}
