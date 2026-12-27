package ws

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
)

type outcome struct {
	info transport.Info
	err  error
}

// handshakePairは、editで通信を書き換えられる中間者を挟んで接続を確立する。
func handshakePair(t *testing.T, serverFeatures, clientFeatures []string, edit func(toClient bool, m map[string]any)) (server, client outcome) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sid, _ := identity.Generate()
	cid, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public, cfg.AllowInsecureWS = true, true
	s := New(sid, cfg)
	s.Features = serverFeatures
	cfg.Public = false
	c := New(cid, cfg)
	c.Features = clientFeatures
	results := make(chan outcome, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, e := websocket.Accept(w, r, nil)
		if e != nil {
			results <- outcome{err: e}
			return
		}
		info, e := s.handshake(ctx, socket, true, "", "plaintext-development")
		results <- outcome{info, e}
		closeReason(socket, e)
	}))
	defer backend.Close()
	dial := func(url string) *websocket.Conn {
		socket, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http"), nil)
		if e != nil {
			t.Error(e)
		}
		return socket
	}
	middle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		near, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer near.CloseNow()
		far := dial(backend.URL)
		defer far.CloseNow()
		pump := func(from, to *websocket.Conn, toClient bool) {
			for {
				_, raw, e := from.Read(ctx)
				if e != nil {
					to.CloseNow()
					return
				}
				var m map[string]any
				_ = json.Unmarshal(raw, &m)
				if edit != nil {
					edit(toClient, m)
				}
				raw, _ = json.Marshal(m)
				if to.Write(ctx, websocket.MessageText, raw) != nil {
					return
				}
			}
		}
		go pump(near, far, false)
		pump(far, near, true)
	}))
	defer middle.Close()
	socket := dial(middle.URL)
	client.info, client.err = c.handshake(ctx, socket, false, "", "plaintext-development")
	socket.CloseNow()
	return <-results, client
}

func TestFeaturesAreNegotiatedAndUnknownNamesIgnored(t *testing.T) {
	server, client := handshakePair(t, []string{"future-x", "summary"}, []string{"summary", "other"}, nil)
	if server.err != nil || client.err != nil {
		t.Fatal(server.err, client.err)
	}
	want := []string{"summary"}
	if !slices.Equal(server.info.Features, want) || !slices.Equal(client.info.Features, want) {
		t.Fatalf("server=%v client=%v", server.info.Features, client.info.Features)
	}
	server, client = handshakePair(t, protocol.Features, nil, nil)
	if server.err != nil || client.err != nil || len(client.info.Features) != 0 {
		t.Fatal("空の一覧で接続できない", server.err, client.err)
	}
}

func TestTamperedFeaturesAreRejected(t *testing.T) {
	for _, message := range []string{"challenge", "hello", "hello_ack"} {
		for name, value := range map[string]any{"追加": []string{"summary", "injected"}, "除去": nil} {
			t.Run(message+"/"+name, func(t *testing.T) {
				server, client := handshakePair(t, []string{"summary"}, []string{"summary"}, func(_ bool, m map[string]any) {
					if m["type"] == message {
						m["features"] = value
					}
				})
				if message == "hello" && server.err == nil || message != "hello" && client.err == nil {
					t.Fatal("書き換えた一覧を受理")
				}
			})
		}
	}
	if server, _ := handshakePair(t, nil, []string{"Bad Name"}, nil); server.err == nil {
		t.Fatal("不正な書式の一覧を受理")
	}
}

func TestOldVersionIsRejectedOnBothSides(t *testing.T) {
	for _, toClient := range []bool{true, false} {
		server, client := handshakePair(t, nil, nil, func(direction bool, m map[string]any) {
			if direction == toClient {
				m["protocol_version"] = "2.0"
			}
		})
		got := server.err
		if toClient {
			got = client.err
		}
		var p *policyError
		if !errors.As(got, &p) || p.reason != "protocol_version" {
			t.Fatalf("toClient=%v: %v", toClient, got)
		}
	}
}
