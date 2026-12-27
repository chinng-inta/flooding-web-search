package ws

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
)

func TestSendWaitsForActualWriteReceipt(t *testing.T) {
	c := newConn(context.Background(), "test", nil, transport.Info{}, config.Defaults().Limits)
	started, release := make(chan struct{}), make(chan struct{})
	c.writeMessage = func(ctx context.Context, _ []byte) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); c.writer() }()
	defer func() { c.Close(); <-writerDone }()
	result := make(chan error, 1)
	go func() { result <- c.Send(context.Background(), protocol.Message{Type: "query", QueryID: "receipt"}) }()
	<-started
	select {
	case err := <-result:
		t.Fatalf("Send returned before writing: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("missing write receipt")
	}
}

func TestCanceledQueryBehindResultNeverWrittenAndSharedSocketSurvives(t *testing.T) {
	for _, kinds := range [][2]string{{"result", "query"}, {"query", "result"}} {
		t.Run(kinds[0]+"_blocks_"+kinds[1], func(t *testing.T) {
			testCanceledQueuedFrame(t, kinds[0], kinds[1])
		})
	}
}

func testCanceledQueuedFrame(t *testing.T, blockedType, canceledType string) {
	c := newConn(context.Background(), "test", nil, transport.Info{}, config.Defaults().Limits)
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var written []string
	var events []transport.FrameEvent
	c.observe = func(event transport.FrameEvent) { mu.Lock(); events = append(events, event); mu.Unlock() }
	c.writeMessage = func(ctx context.Context, raw []byte) error {
		var message protocol.Message
		if err := json.Unmarshal(raw, &message); err != nil {
			return err
		}
		if message.QueryID == "busy" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		mu.Lock()
		written = append(written, message.QueryID)
		mu.Unlock()
		return nil
	}
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); c.writer() }()
	defer func() { c.Close(); <-writerDone }()
	first := make(chan error, 1)
	go func() { first <- c.Send(context.Background(), protocol.Message{Type: blockedType, QueryID: "busy"}) }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := c.Send(ctx, protocol.Message{Type: canceledType, QueryID: "expired"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := c.Send(context.Background(), protocol.Message{Type: "query", QueryID: "next"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(written) != 2 || written[0] != "busy" || written[1] != "next" {
		t.Fatal("late query written", written)
	}
	failures := 0
	for _, event := range events {
		if event.QueryID == "expired" && event.Stage == "failed" && event.Reason == "deadline_exceeded" {
			failures++
		}
	}
	if failures != 1 {
		t.Fatalf("canceled frame not observable exactly once: %+v", events)
	}
	if c.ctx.Err() != nil {
		t.Fatal("queued cancellation closed shared socket")
	}
}

func TestInProgressCancellationRetiresWriteBeforeSendReturns(t *testing.T) {
	c := newConn(context.Background(), "test", nil, transport.Info{}, config.Defaults().Limits)
	var active atomic.Int32
	started := make(chan struct{})
	c.writeMessage = func(ctx context.Context, _ []byte) error {
		active.Add(1)
		close(started)
		defer active.Add(-1)
		<-ctx.Done()
		return ctx.Err()
	}
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); c.writer() }()
	defer func() { c.Close(); <-writerDone }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- c.Send(ctx, protocol.Message{Type: "query", QueryID: "blocked"}) }()
	<-started
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if active.Load() != 0 {
		t.Fatal("write survived Send deadline")
	}
}

func TestCloseAccountsForEveryQueuedWrite(t *testing.T) {
	c := newConn(context.Background(), "test", nil, transport.Info{}, config.Defaults().Limits)
	started := make(chan struct{})
	c.writeMessage = func(ctx context.Context, _ []byte) error { close(started); <-ctx.Done(); return ctx.Err() }
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); c.writer() }()
	results := make(chan error, 2)
	go func() { results <- c.Send(context.Background(), protocol.Message{Type: "query", QueryID: "active"}) }()
	<-started
	queuedFrame, err := c.enqueue(context.Background(), protocol.Message{Type: "done", QueryID: "queued"})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	select {
	case err := <-results:
		if err == nil {
			t.Fatal("closed write succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("active Send leaked")
	}
	select {
	case <-queuedFrame.done:
		if queuedFrame.err == nil {
			t.Fatal("queued write succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("queued receipt leaked")
	}
	<-writerDone
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dataCount != 0 || c.controlCount != 0 || c.bytes != 0 || c.controlBytes != 0 {
		t.Fatal("queue accounting leaked")
	}
}

func TestActualWebSocketWriteToNonReadingPeerHonorsDeadline(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer socket.CloseNow()
		<-release // Deliberately stop reading to exhaust the TCP send buffer.
	}))
	defer server.Close()
	defer close(release)
	socket, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	limits := config.Defaults().Limits
	limits.FrameBytes, limits.WriterQueueBytes = 16<<20, 16<<20
	limits.WriteTimeout = 100 * time.Millisecond
	c := newConn(context.Background(), "stalled-tcp", socket, transport.Info{}, limits)
	started := make(chan struct{})
	writeMessage := c.writeMessage
	c.writeMessage = func(ctx context.Context, raw []byte) error {
		close(started)
		return writeMessage(ctx, raw)
	}
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); c.writer() }()
	defer func() { c.Close(); <-writerDone }()
	// Start the short deadline in the writer, after JSON encoding. Under -race
	// encoding this large frame can itself take over a second.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Oversized query text is intentional: exercise the transport independently
	// of query validation, with enough bytes to block a real TCP socket.
	err = c.Send(ctx, protocol.Message{Type: "query", QueryID: "blocked-tcp", Q: strings.Repeat("x", 8<<20)})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled TCP write: %v", err)
	}
	select {
	case <-started:
	default:
		t.Fatal("write never started; cancellation of an active socket was not tested")
	}
	select {
	case <-writerDone:
	case <-time.After(time.Second):
		t.Fatal("socket writer survived canceled Send")
	}
}
