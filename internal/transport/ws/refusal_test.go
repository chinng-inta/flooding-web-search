package ws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// 前の試験の終了処理が並行して書くことがあるため、読み書きを排他する。
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func captureLogs(t *testing.T) *logBuffer {
	t.Helper()
	var b logBuffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &b
}

type refusalLine struct {
	Msg        string `json:"msg"`
	Reason     string `json:"reason"`
	RemoteIP   string `json:"remote_ip"`
	Suppressed int    `json:"suppressed"`
}

func refusalLines(t *testing.T, b *logBuffer) []refusalLine {
	t.Helper()
	var lines []refusalLine
	for _, raw := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if raw == "" {
			continue
		}
		var line refusalLine
		if e := json.Unmarshal([]byte(raw), &line); e != nil {
			t.Fatal(e)
		}
		if line.Msg == "接続を拒否" {
			lines = append(lines, line)
		}
	}
	return lines
}

type countingHandler struct {
	*captureHandler
	reasons []string
}

func (h *countingHandler) OnConnectionRejected(reason string) { h.reasons = append(h.reasons, reason) }

func TestRefusalLogNamesReasonWithoutChangingResponse(t *testing.T) {
	const marker = "HEADER-MARKER"
	for _, tt := range []struct {
		name, remote, reason, ip string
		values                   []string
	}{
		{"untrusted", "192.0.2.7:1000", "untrusted_proxy", "192.0.2.7", []string{marker}},
		{"untrusted ipv6", "[2001:db8::7]:1000", "untrusted_proxy", "2001:db8::7", nil},
		{"missing", "127.0.0.1:1000", "client_ip_header_missing", "127.0.0.1", nil},
		{"two lines", "127.0.0.1:1000", "client_ip_header_multiple", "127.0.0.1", []string{"192.0.2.1", marker}},
		{"list", "127.0.0.1:1000", "client_ip_header_multiple", "127.0.0.1", []string{marker + ", 192.0.2.2"}},
		{"garbage", "127.0.0.1:1000", "client_ip_header_invalid", "127.0.0.1", []string{marker + "\n{\"msg\":\"forged\"}" + strings.Repeat("x", 4096)}},
		{"empty", "127.0.0.1:1000", "client_ip_header_invalid", "127.0.0.1", []string{""}},
		{"remote", marker, "remote_address", "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			id, _ := identity.Generate()
			cfg := config.Defaults()
			cfg.AuthMode = config.AuthProxy
			cfg.TrustedProxies = []string{"127.0.0.1/32"}
			req := httptest.NewRequest("GET", "http://origin/ws?q="+marker, nil)
			req.RemoteAddr = tt.remote
			req.Header["X-Forwarded-For"] = tt.values
			w := httptest.NewRecorder()
			h := &countingHandler{captureHandler: capture()}
			New(id, cfg).handler(context.Background(), h).ServeHTTP(w, req)
			if w.Code != http.StatusForbidden || w.Body.String() != "remote_address_or_proxy\n" {
				t.Fatalf("response changed: %d %q", w.Code, w.Body.String())
			}
			if len(h.reasons) != 1 || h.reasons[0] != "remote_address_or_proxy" {
				t.Fatalf("metric reason changed: %v", h.reasons)
			}
			lines := refusalLines(t, logs)
			if len(lines) != 1 || lines[0].Reason != tt.reason || lines[0].RemoteIP != tt.ip || lines[0].Suppressed != 0 {
				t.Fatalf("log: %+v", lines)
			}
			if strings.Contains(logs.String(), marker) || strings.Contains(logs.String(), "forged") || len(logs.String()) > 512 {
				t.Fatalf("untrusted value logged: %s", logs.String())
			}
		})
	}
}

func TestAcceptedProxyRequestIsNotLogged(t *testing.T) {
	logs := captureLogs(t)
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.AuthMode = config.AuthProxy
	cfg.TrustedProxies = []string{"127.0.0.1/32"}
	req := httptest.NewRequest("GET", "http://origin/ws", nil)
	req.RemoteAddr = "127.0.0.1:1000"
	req.Header.Set("X-Forwarded-For", "192.0.2.1")
	w := httptest.NewRecorder()
	New(id, cfg).handler(context.Background(), capture()).ServeHTTP(w, req)
	if w.Code == http.StatusForbidden || len(refusalLines(t, logs)) != 0 {
		t.Fatal(w.Code, logs.String())
	}
}

func TestRefusalLogIsBoundedAndCountsSuppressed(t *testing.T) {
	logs := captureLogs(t)
	var l refusalLog
	start := time.Now()
	const attempts = 1000
	for i := range attempts {
		l.record(errUntrustedProxy, "192.0.2.7:1000", start.Add(time.Duration(i)*time.Millisecond))
	}
	if n := len(refusalLines(t, logs)); n != config.RefusalLogBurst {
		t.Fatalf("lines=%d", n)
	}
	// 別の理由は、あふれた理由に隠されない。
	l.record(errClientIPMultiple, "127.0.0.1:1000", start.Add(time.Second))
	l.record(errUntrustedProxy, "192.0.2.8:1000", start.Add(config.RefusalLogInterval))
	l.record(errUntrustedProxy, "192.0.2.8:1000", start.Add(config.RefusalLogInterval))
	lines := refusalLines(t, logs)[config.RefusalLogBurst:]
	if len(lines) != 3 || lines[0].Reason != errClientIPMultiple.Error() || lines[0].Suppressed != 0 || lines[1].Suppressed != attempts-config.RefusalLogBurst || lines[2].Suppressed != 0 {
		t.Fatalf("%+v", lines)
	}
	if len(l.windows) != 2 {
		t.Fatalf("state=%d", len(l.windows))
	}
}

// 状態は理由の種類の数を超えない。requestIPが固定の値以外を返すと、上限がなくなる。
func TestRequestIPReturnsOnlyFixedReasons(t *testing.T) {
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.AuthMode = config.AuthProxy
	cfg.TrustedProxies = []string{"127.0.0.1/32"}
	tr := New(id, cfg)
	fixed := []error{errRemoteAddress, errUntrustedProxy, errClientIPMissing, errClientIPMultiple, errClientIPInvalid}
	for _, remote := range []string{"", "a", "a:b:c", "192.0.2.1:1", "127.0.0.1:1"} {
		for _, values := range [][]string{nil, {""}, {"x"}, {"y"}, {"1,2"}, {"1", "2"}} {
			r := httptest.NewRequest("GET", "http://origin/ws", nil)
			r.RemoteAddr = remote
			r.Header["X-Forwarded-For"] = values
			_, e := tr.requestIP(r)
			known := false
			for _, want := range fixed {
				known = known || errors.Is(e, want)
			}
			if !known {
				t.Fatalf("%q %q: %v", remote, values, e)
			}
		}
	}
}
