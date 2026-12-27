package node

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/oklog/ulid/v2"
)

type receiptConn struct {
	*testConn
	send func(context.Context, protocol.Message) error
}

type logBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func (c *receiptConn) Send(ctx context.Context, m protocol.Message) error { return c.send(ctx, m) }

func TestSearchDeadlineIncludesBlockedSendFailure(t *testing.T) {
	n, _ := makeNode(t, "origin", false, false, 0)
	remote, _ := makeNode(t, "remote", true, false, 0)
	var logs logBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	var active atomic.Int32
	c := &receiptConn{testConn: newTestConn("blocked", remote.PeerID, true)}
	c.send = func(ctx context.Context, _ protocol.Message) error {
		active.Add(1)
		defer active.Add(-1)
		<-ctx.Done()
		return ctx.Err()
	}
	n.OnConnect(c)
	response, err := n.Search(context.Background(), "search", Options{Timeout: 70 * time.Millisecond})
	if err != nil || response.Complete || response.Stats.Sent != 0 || response.Stats.Failed != 1 || response.Stats.TimedOut != 1 {
		t.Fatalf("blocked send hidden from final stats: %+v %v", response, err)
	}
	if active.Load() != 0 {
		t.Fatal("send survived job completion")
	}
	if !strings.Contains(logs.String(), response.QueryID) || !strings.Contains(logs.String(), "検索要求送信失敗") || !strings.Contains(logs.String(), "deadline_exceeded") {
		t.Fatalf("failure lacks correlated diagnostic: %s", logs.String())
	}
}

func TestSearchWaitsForReceiptEvenWhenDoneArrivesFirst(t *testing.T) {
	n, _ := makeNode(t, "origin", false, false, 0)
	remote, _ := makeNode(t, "remote", true, false, 0)
	started, release := make(chan struct{}), make(chan struct{})
	c := &receiptConn{testConn: newTestConn("delayed-receipt", remote.PeerID, true)}
	c.send = func(ctx context.Context, m protocol.Message) error {
		n.OnMessage(c, protocol.Message{Type: "done", QueryID: m.QueryID, From: remote.PeerID, Stats: protocol.Stats{Received: 1}})
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	n.OnConnect(c)
	result := make(chan Response, 1)
	go func() {
		response, _ := n.Search(context.Background(), "search", Options{})
		result <- response
	}()
	<-started
	select {
	case response := <-result:
		t.Fatalf("finished before send receipt: %+v", response)
	default:
	}
	close(release)
	select {
	case response := <-result:
		if !response.Complete || response.Stats.Sent != 1 || response.Stats.Received != 1 {
			t.Fatalf("receipt lost or double counted: %+v", response)
		}
	case <-time.After(time.Second):
		t.Fatal("send receipt was not processed")
	}
}

func TestSearchResponseTimeoutIdentifiesPendingPeer(t *testing.T) {
	n, _ := makeNode(t, "origin", false, false, 0)
	remote, _ := makeNode(t, "unresponsive", true, false, 0)
	var logs logBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	c := &receiptConn{testConn: newTestConn("unresponsive", remote.PeerID, true)}
	c.send = func(context.Context, protocol.Message) error { return nil }
	n.OnConnect(c)
	response, err := n.Search(context.Background(), "search", Options{Timeout: 70 * time.Millisecond})
	if err != nil || response.Complete || response.Stats.Sent != 1 || response.Stats.TimedOut != 1 {
		t.Fatalf("unexpected timeout result: %+v %v", response, err)
	}
	diagnostic := logs.String()
	if !strings.Contains(diagnostic, "検索経路待機終了") || !strings.Contains(diagnostic, remote.PeerID) || !strings.Contains(diagnostic, response.QueryID) || !strings.Contains(diagnostic, `"phase":"response"`) {
		t.Fatalf("response timeout lacks peer and phase: %s", diagnostic)
	}
}

func TestRemoteTimeoutDoneIsNotSilent(t *testing.T) {
	n, _ := makeNode(t, "origin", false, false, 0)
	remote, _ := makeNode(t, "remote", true, false, 0)
	var logs logBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	c := &receiptConn{testConn: newTestConn("remote-timeout", remote.PeerID, true)}
	c.send = func(_ context.Context, m protocol.Message) error {
		n.OnMessage(c, protocol.Message{Type: "done", QueryID: m.QueryID, From: remote.PeerID, Stats: protocol.Stats{Received: 1, TimedOut: 1}})
		return nil
	}
	n.OnConnect(c)
	response, err := n.Search(context.Background(), "search", Options{})
	if err != nil || response.Complete || response.Stats.TimedOut != 1 {
		t.Fatalf("remote timeout: %+v %v", response, err)
	}
	if !strings.Contains(logs.String(), "下流検索不完了") || !strings.Contains(logs.String(), remote.PeerID) || !strings.Contains(logs.String(), "remote_incomplete") {
		t.Fatalf("remote failure not attributable: %s", logs.String())
	}
}

func frameCount(t *testing.T, n *Node, kind, reason string) float64 {
	t.Helper()
	families, err := n.Metrics.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "fws_transport_frames_total" {
			continue
		}
		for _, metric := range family.Metric {
			labels := map[string]string{}
			for _, label := range metric.Label {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["direction"] == "receive" && labels["stage"] == "dropped" && labels["message_type"] == kind && labels["reason"] == reason {
				return metric.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestExpiredAndLateFramesHaveDropMetrics(t *testing.T) {
	n, _ := makeNode(t, "relay", true, false, 0)
	remote, _ := makeNode(t, "remote", false, false, 0)
	c := newTestConn("peer", remote.PeerID, false)
	q := protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 1, Deadline: time.Now().Add(-time.Second)}
	n.OnMessage(c, q)
	select {
	case response := <-c.messages:
		if response.Type != "done" || response.Stats.TimedOut != 1 {
			t.Fatal(response)
		}
	case <-time.After(time.Second):
		t.Fatal("expiry response missing")
	}
	for _, kind := range []string{"result", "done"} {
		n.OnMessage(c, protocol.Message{Type: kind, QueryID: q.QueryID})
		if frameCount(t, n, kind, "unknown_query") != 1 {
			t.Fatalf("silent late %s", kind)
		}
	}
	if frameCount(t, n, "query", "deadline_expired") != 1 {
		t.Fatal("silent expired query")
	}
}
