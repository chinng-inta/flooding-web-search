package alert

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

const (
	CertificateOK           = "ok"
	CertificateExpiring     = "certificate_expiring"
	CertificateExpired      = "certificate_expired"
	CertificateReloadFailed = "certificate_reload_failed"
	certificateRecovered    = "certificate_recovered"
)

// CertificateStateは証明書の状態を1つの名前にまとめる。warnBeforeが0なら有効期間から決める。
func CertificateState(s transport.CertificateStatus, warnBefore time.Duration, now time.Time) string {
	if warnBefore == 0 {
		warnBefore = min(s.NotAfter.Sub(s.NotBefore)/config.CertificateWarnFraction, config.CertificateWarnMax)
	}
	switch {
	case !now.Before(s.NotAfter):
		return CertificateExpired
	case s.NotAfter.Sub(now) < warnBefore:
		return CertificateExpiring
	case s.ReloadError != "" && now.Sub(s.ReloadFailedSince) >= config.CertificateReloadGrace:
		return CertificateReloadFailed
	}
	return CertificateOK
}

// CertificateMonitorは証明書を定期的に確認し、状態の変化と継続をログと通知先へ知らせる。
type CertificateMonitor struct {
	Check      func() (transport.CertificateStatus, bool)
	WarnBefore time.Duration
	Send       Sender // nilなら送らない
	PeerID     string

	logged, sent                string
	nextLog, nextSend, nextFail time.Time
}

// Runはctxの終了まで戻らない。
func (m *CertificateMonitor) Run(ctx context.Context, interval time.Duration) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if m.tick(ctx, time.Now()) {
			timer.Reset(interval)
		} else {
			// 待ち受けの準備中。最初の警告を1周期遅らせない。
			timer.Reset(min(interval, config.CertificateStartupRetry))
		}
	}
}

// tickは、証明書の状態を確認できたかを返す。
func (m *CertificateMonitor) tick(ctx context.Context, now time.Time) bool {
	s, ok := m.Check()
	if !ok {
		return false
	}
	state := CertificateState(s, m.WarnBefore, now)
	message := Message{Event: state, Severity: "warning", PeerID: m.PeerID, Time: now.UTC()}
	left := s.NotAfter.Sub(now).Truncate(time.Minute)
	switch state {
	case CertificateExpired:
		message.Severity = "critical"
		message.Text = fmt.Sprintf("TLS証明書の期限が切れています（期限 %s）。新しい接続を受けられません", s.NotAfter.UTC().Format(time.RFC3339))
	case CertificateExpiring:
		message.Text = fmt.Sprintf("TLS証明書の残り期限が短くなっています（残り %s、期限 %s）。自動更新を確認してください", left, s.NotAfter.UTC().Format(time.RFC3339))
	case CertificateReloadFailed:
		message.Text = fmt.Sprintf("TLS証明書を再読み込みできません。直前の証明書を使い続けています（残り %s）", left)
	default:
		message.Event, message.Severity = certificateRecovered, "info"
		message.Text = fmt.Sprintf("TLS証明書は正常な状態に戻りました（期限 %s）", s.NotAfter.UTC().Format(time.RFC3339))
	}
	attributes := []any{"event", message.Event, "not_after", s.NotAfter, "reload_error", s.ReloadError, "peer_id", m.PeerID, "query_id", "", "hops_remaining", 0}
	if state != CertificateOK {
		if state != m.logged || !now.Before(m.nextLog) {
			level := slog.LevelWarn
			if state == CertificateExpired {
				level = slog.LevelError
			}
			slog.Log(ctx, level, message.Text, attributes...)
			m.nextLog = now.Add(config.AlertLogInterval)
		}
	} else if m.logged != "" && m.logged != CertificateOK {
		slog.Info(message.Text, attributes...)
	}
	m.logged = state

	if m.Send == nil || now.Before(m.nextFail) {
		return true
	}
	if state == CertificateOK && (m.sent == "" || m.sent == CertificateOK) || state != CertificateOK && state == m.sent && now.Before(m.nextSend) {
		return true
	}
	if e := m.Send(ctx, message); e != nil {
		slog.Warn("警告の通知に失敗", "event", message.Event, "error", e, "peer_id", m.PeerID, "query_id", "", "hops_remaining", 0)
		m.nextFail = now.Add(config.AlertRetryInterval)
		return true
	}
	m.sent, m.nextSend, m.nextFail = state, now.Add(config.AlertResendInterval), time.Time{}
	return true
}
