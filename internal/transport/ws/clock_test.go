package ws

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/oklog/ulid/v2"
)

// 送信元の時計が1日ずれていても、受信した検索の期限は自分の時計での残り時間になる。
func TestReceivedDeadlineIgnoresSenderClock(t *testing.T) {
	h := capture()
	f := serve(t, config.AdmissionOpen, h, nil)
	id, _ := identity.Generate()
	socket := f.join(t, id)
	for _, skew := range []time.Duration{-24 * time.Hour, -2 * time.Second, 0, 24 * time.Hour} {
		m := protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 1, Deadline: time.Now().Add(skew + 3*time.Second), RemainingMS: 3000}
		if err := write(f.ctx, socket, m); err != nil {
			t.Fatal(err)
		}
		got := <-h.messages
		if left := time.Until(got.Deadline); left < 2*time.Second || left > 3*time.Second {
			t.Errorf("時計のずれ %v: 残り %v", skew, left)
		}
	}
}

// 送信待ちの間に減った分も、残り時間に反映する。
func TestRemainingIsStampedWhenWritten(t *testing.T) {
	c := newConn(context.Background(), "test", nil, transport.Info{}, config.Defaults().Limits)
	release, frames := make(chan struct{}), make(chan []byte, 2)
	c.writeMessage = func(_ context.Context, raw []byte) error {
		frames <- raw
		<-release
		return nil
	}
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); c.writer() }()
	defer func() { c.Close(); <-writerDone }()
	send := func(m protocol.Message) { go func() { _ = c.Send(context.Background(), m) }() }
	send(protocol.Message{Type: "result", QueryID: "first"})
	<-frames
	const wait = 200 * time.Millisecond
	if _, err := c.enqueue(context.Background(), protocol.Message{Type: "query", Q: "検索", Deadline: time.Now().Add(3 * time.Second), RemainingMS: 99999}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(wait)
	close(release)
	var m protocol.Message
	if err := json.Unmarshal(<-frames, &m); err != nil {
		t.Fatal(err)
	}
	if m.Q != "検索" || m.RemainingMS <= 0 || m.RemainingMS > (3*time.Second-wait).Milliseconds() {
		t.Fatalf("remaining_ms %d", m.RemainingMS)
	}
}
