package transport

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// FrameEvent carries metadata only, never query text, hits, keys, or payloads.
type FrameEvent struct {
	Direction, Stage, Type, Reason string
	QueryID, PeerID                string
	Bytes                          int
	HopsRemaining                  int
	Deadline                       time.Time
	Err                            error
}

type FrameObserver interface{ OnTransportEvent(FrameEvent) }

// ConnectionObserverは、接続を断った、または規則違反で切った理由を数える任意拡張。
// 理由はこのピアが決めた固定の名前だけを渡す。相手が送った文字列は渡さない。
type ConnectionObserver interface{ OnConnectionRejected(reason string) }

func Reject(h Handler, reason string) {
	if observer, ok := h.(ConnectionObserver); ok {
		observer.OnConnectionRejected(reason)
	}
}

func FrameType(kind string) string {
	switch kind {
	case "query", "result", "done", "dup", "ping":
		return kind
	default:
		return "unknown"
	}
}

func FailureReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, ErrQueueFull):
		return "queue_full"
	case errors.Is(err, ErrMessageTooLarge):
		return "message_too_large"
	case errors.Is(err, ErrConnectionClosed):
		return "connection_closed"
	default:
		return "io_error"
	}
}

func Observe(h Handler, event FrameEvent) {
	event.Type = FrameType(event.Type)
	if observer, ok := h.(FrameObserver); ok {
		observer.OnTransportEvent(event)
	}
	level := slog.LevelDebug
	if event.Stage == "failed" || event.Stage == "dropped" || event.Stage == "rejected" {
		level = slog.LevelWarn
	} else if event.Type == "query" && (event.Stage == "written" || event.Stage == "read") {
		level = slog.LevelInfo
	}
	attributes := []any{
		"direction", event.Direction, "stage", event.Stage, "message_type", event.Type,
		"reason", event.Reason, "query_id", event.QueryID, "peer_id", event.PeerID,
		"hops_remaining", event.HopsRemaining, "bytes", event.Bytes, "error", event.Err}
	if event.Type == "query" && !event.Deadline.IsZero() {
		attributes = append(attributes, "deadline", event.Deadline, "deadline_remaining_ms", time.Until(event.Deadline).Milliseconds())
	}
	slog.Log(context.Background(), level, "トランスポートフレーム", attributes...)
}
