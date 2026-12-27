package alert

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

func certificate(now time.Time, lifetime, left time.Duration) transport.CertificateStatus {
	end := now.Add(left)
	return transport.CertificateStatus{NotBefore: end.Add(-lifetime), NotAfter: end}
}

func TestCertificateState(t *testing.T) {
	now := time.Now()
	const short, long = 160 * time.Hour, 90 * 24 * time.Hour
	failed := certificate(now, short, 100*time.Hour)
	failed.ReloadError, failed.ReloadFailedSince = "x", now.Add(-config.CertificateReloadGrace)
	replacing := failed
	replacing.ReloadFailedSince = now.Add(-time.Minute)
	for _, tc := range []struct {
		name string
		s    transport.CertificateStatus
		warn time.Duration
		want string
	}{
		{"約6日の証明書は残り40時間まで正常", certificate(now, short, 41*time.Hour), 0, CertificateOK},
		{"約6日の証明書の残り40時間未満", certificate(now, short, 39*time.Hour), 0, CertificateExpiring},
		{"90日の証明書は14日で頭打ち", certificate(now, long, 15*24*time.Hour), 0, CertificateOK},
		{"90日の証明書の残り14日未満", certificate(now, long, 13*24*time.Hour), 0, CertificateExpiring},
		{"明示した残り期間", certificate(now, short, 90*time.Hour), 100 * time.Hour, CertificateExpiring},
		{"期限切れ", certificate(now, short, 0), 0, CertificateExpired},
		{"再読み込みの失敗が続く", failed, 0, CertificateReloadFailed},
		{"置き換え途中", replacing, 0, CertificateOK},
	} {
		if got := CertificateState(tc.s, tc.warn, now); got != tc.want {
			t.Errorf("%s: %s want=%s", tc.name, got, tc.want)
		}
	}
}

func TestCertificateMonitorNotifiesOnChangeRepeatAndRecovery(t *testing.T) {
	now := time.Now()
	status := certificate(now, 160*time.Hour, 100*time.Hour)
	var events []string
	var fail error
	m := &CertificateMonitor{Check: func() (transport.CertificateStatus, bool) { return status, true }, Send: func(_ context.Context, m Message) error {
		if fail != nil {
			return fail
		}
		events = append(events, m.Event)
		return nil
	}}
	expect := func(why string, want ...string) {
		t.Helper()
		if strings.Join(events, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: %v want=%v", why, events, want)
		}
		events = nil
	}
	step := func(d time.Duration) { now = now.Add(d); m.tick(context.Background(), now) }
	step(0)
	expect("正常なら送らない")
	fail = errors.New("down")
	step(61 * time.Hour) // 残り39時間
	fail = nil
	step(time.Minute)
	expect("失敗直後は再送しない")
	step(config.AlertRetryInterval)
	expect("間隔を置いて再送", CertificateExpiring)
	step(time.Hour)
	expect("同じ状態は繰り返さない")
	step(config.AlertResendInterval)
	expect("続いていれば1日ごと", CertificateExpiring)
	step(24 * time.Hour)
	expect("期限切れ", CertificateExpired)
	status = certificate(now, 160*time.Hour, 160*time.Hour)
	step(time.Minute)
	expect("復旧", certificateRecovered)
	step(time.Minute)
	expect("復旧は1回だけ")
}

func TestWebhookIsOptionalAndHidesURL(t *testing.T) {
	if Webhook("") != nil {
		t.Fatal("未設定なのに送信先がある")
	}
	var got Message
	code := 204
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Error(r.Method, r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(code)
	}))
	send := Webhook(s.URL + "/secret-token")
	if e := send(context.Background(), Message{Event: "x", Text: "本文"}); e != nil || got.Event != "x" || got.Text != "本文" {
		t.Fatal(got, e)
	}
	code = 500
	if e := send(context.Background(), Message{}); e == nil {
		t.Fatal("失敗応答を成功とした")
	}
	s.Close()
	if e := send(context.Background(), Message{}); e == nil || strings.Contains(e.Error(), "secret-token") {
		t.Fatal("URLが漏れるか、失敗を返さない", e)
	}
}

// 起動直後に証明書がまだ読めなくても、次の周期を待たずに確認し直す。
func TestMonitorRetriesUntilCertificateIsAvailable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	calls := 0
	sent := make(chan string, 1)
	m := &CertificateMonitor{Check: func() (transport.CertificateStatus, bool) {
		calls++
		return certificate(time.Now(), 160*time.Hour, time.Hour), calls > 1
	}, Send: func(_ context.Context, m Message) error { sent <- m.Event; return nil }}
	go m.Run(ctx, time.Hour)
	select {
	case e := <-sent:
		if e != CertificateExpiring {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal("次の周期まで確認しない")
	}
}
