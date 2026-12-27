package node

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/oklog/ulid/v2"
	"strings"
	"testing"
	"time"
)

func review4Children(t *testing.T) (map[string]child, []*testConn) {
	t.Helper()
	out := map[string]child{}
	var leaves []*testConn
	for i := 0; i < 3; i++ {
		id, _ := testIdentity()
		c := newTestConn(fmt.Sprint("relay", i), id.PeerID(), true)
		out[c.ID()] = child{c, 1}
	}
	for i := 0; i < 20; i++ {
		id, _ := testIdentity()
		c := newTestConn(fmt.Sprint("leaf", i), id.PeerID(), false)
		out[c.ID()] = child{c, 0}
		leaves = append(leaves, c)
	}
	return out, leaves
}
func paddedResult(t *testing.T, j *job, from string, rank int) protocol.Message {
	t.Helper()
	m := protocol.Message{Type: "result", QueryID: j.q.QueryID, From: from}
	for i := 1; i <= j.q.TopK; i++ {
		m.Hits = append(m.Hits, protocol.Hit{URL: fmt.Sprintf("https://e.test/%d", i), Rank: i})
	}
	m = signed(t, j.q, m)
	m.Hits = m.Hits[rank-1 : rank]
	b, e := json.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	// 既知フィールドは正常、未知フィールドだけでwire上限まで埋める。
	raw := string(b[:len(b)-1]) + `,"padding":"` + strings.Repeat("x", config.MaxResultBytes-len(b)-len(`,"padding":""`)) + `"}`
	if len(raw) != config.MaxResultBytes {
		t.Fatal(len(raw))
	}
	if e = json.Unmarshal([]byte(raw), &m); e != nil {
		t.Fatal(e)
	}
	m.WireBytes = len(raw)
	return m
}
func TestResultByteReservationsProtectOtherPaths(t *testing.T) {
	for _, top := range []int{20, 50} {
		t.Run(fmt.Sprint(top), func(t *testing.T) {
			n, _ := makeNode(t, "P", true, true, 0)
			children, leaves := review4Children(t)
			j := probeJob(t, n, children, top)
			for rank := 1; rank <= min(top, 32); rank++ {
				_, _, e := n.filterResult(j, leaves[0], paddedResult(t, j, leaves[0].Info().PeerID, rank))
				if e != nil {
					t.Fatal(e)
				}
			}
			if j.resultBytes >= n.Config.Limits.QueryResultBytes {
				t.Fatal("single path exhausted total budget")
			}
			// 悪意ある経路の後から来ても、各兄弟と自索引には1フレーム分が残る。
			for _, c := range leaves[1:] {
				got, drop, e := n.filterResult(j, c, paddedResult(t, j, c.Info().PeerID, 1))
				if e != nil || drop || len(got.Hits) != 1 {
					t.Fatalf("sibling lost: %s %v %v", c.ID(), drop, e)
				}
			}
			local := paddedResult(t, j, n.PeerID, 1)
			if got, drop, e := n.filterResult(j, nil, local); e != nil || drop || len(got.Hits) != 1 {
				t.Fatal("local reservation lost", drop, e)
			}
			if j.resultBytes > n.Config.Limits.QueryResultBytes {
				t.Fatal("global cap exceeded")
			}
		})
	}
}
func TestUnusedByteReservationReleasedAtDone(t *testing.T) {
	n, _ := makeNode(t, "P", true, true, 0)
	children, _ := review4Children(t)
	j := probeJob(t, n, children, 50)
	for _, c := range children {
		n.OnMessage(c.conn, protocol.Message{Type: "done", QueryID: j.q.QueryID, From: c.conn.Info().PeerID})
	}
	// 他経路の予約が残ったままなら、ローカル32フレームを受理できない。
	for rank := 1; rank <= 32; rank++ {
		m := paddedResult(t, j, n.PeerID, rank)
		got, drop, e := n.filterResult(j, nil, m)
		if e != nil || drop || len(got.Hits) != 1 {
			t.Fatal(rank, drop, e)
		}
	}
	if j.resultBytes != n.Config.Limits.QueryResultBytes {
		t.Fatal(j.resultBytes)
	}
}
func TestDoneResultsDoNotConsumeAnyBudget(t *testing.T) {
	n, _ := makeNode(t, "P", true, true, 0)
	children, leaves := review4Children(t)
	j := probeJob(t, n, children, 20)
	c := leaves[0]
	n.OnMessage(c, protocol.Message{Type: "done", QueryID: j.q.QueryID, From: c.Info().PeerID})
	for rank := 1; rank <= 20; rank++ {
		n.OnMessage(c, paddedResult(t, j, c.Info().PeerID, rank))
	}
	p := j.paths[c.ID()]
	if p.terminal == nil || len(p.events) != 0 || p.messages != 0 || p.bytes != 0 || j.resultBytes != 0 || j.resultHits != 0 {
		t.Fatalf("post-done accounting: path=%+v bytes=%d hits=%d", p, j.resultBytes, j.resultHits)
	}
}
func TestExpiredAndStoppedQueriesDoNotCountAsRateViolations(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		t.Run(fmt.Sprint(stopped), func(t *testing.T) {
			n, _ := makeNode(t, "P", true, false, 0)
			id, _ := testIdentity()
			c := newTestConn("caller", id.PeerID(), false)
			n.Config.Limits.Rate = 0.000001
			n.rates[id.PeerID()] = &bucket{last: time.Now(), violations: 3}
			if stopped {
				n.cancel()
			}
			for i := 0; i < 12; i++ {
				n.OnMessage(c, protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 1, Deadline: time.Now().Add(-time.Second)})
			}
			if c.closed.Load() != 0 || n.rates[id.PeerID()].violations != 3 {
				t.Fatal("expired/stopped query treated as abuse")
			}
			if !stopped {
				for i := 0; i < 12; i++ {
					if m := <-c.messages; m.Stats.TimedOut != 1 || m.Stats.Rejected != 0 {
						t.Fatal(m)
					}
				}
			}
		})
	}
}
func TestOutboundExplicitCapacityAndRejectedOnly(t *testing.T) {
	n, _ := makeNode(t, "P", false, true, 0)
	id, _ := testIdentity()
	now := time.Now()
	n.Config.TrustedRelays = []string{id.PeerID()}
	for i := 0; i < 10; i++ {
		if !n.consumeOutbound(id.PeerID(), now) {
			t.Fatal(i)
		}
	}
	if n.consumeOutbound(id.PeerID(), now) {
		t.Fatal("local trust implied remote trust")
	}
	n.Config.Peers = []config.Peer{{PeerID: id.PeerID(), QueryRate: 20, QueryBurst: 40}}
	delete(n.outRates, id.PeerID())
	for i := 0; i < 40; i++ {
		if !n.consumeOutbound(id.PeerID(), now) {
			t.Fatal(i)
		}
	}
	if n.consumeOutbound(id.PeerID(), now) {
		t.Fatal("burst overflow")
	}
	// 通信接続の置換は同じ鍵のbucketをリセットしない。
	if n.consumeOutbound(id.PeerID(), now) {
		t.Fatal("bucket reset")
	}
	relay, _ := makeNode(t, "relay", true, true, 0)
	connect(n, relay)
	n.Config.Limits.Burst = 1
	n.Config.Limits.Rate = 0.000001
	first, e := n.Search(context.Background(), "search", Options{})
	if e != nil || !first.Complete {
		t.Fatal(first, e)
	}
	second, e := n.Search(context.Background(), "search", Options{})
	if e != nil || second.Stats.Failed != 0 || second.Stats.Rejected != 1 || !second.Partial {
		t.Fatal(second, e)
	}
	samples, e := n.Metrics.Registry.Gather()
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, s := range samples {
		if s.GetName() == "fws_query_outbound_rate_rejected_total" {
			found = true
			if s.Metric[0].Counter.GetValue() != 1 {
				t.Fatal(s)
			}
		}
	}
	if !found {
		t.Fatal("missing metric")
	}
}
func TestRejectLogsRemainLimitedAcrossSuccessfulQueries(t *testing.T) {
	n, _ := makeNode(t, "P", true, false, 0)
	id, _ := testIdentity()
	now := time.Now()
	n.consumeRate(id.PeerID(), now)
	if !n.allowRejectLog(id.PeerID(), now) {
		t.Fatal("first warning lost")
	}
	n.consumeRate(id.PeerID(), now)
	if n.allowRejectLog(id.PeerID(), now.Add(config.RejectLogInterval/2)) {
		t.Fatal("success reset log limit")
	}
	if !n.allowRejectLog(id.PeerID(), now.Add(config.RejectLogInterval)) {
		t.Fatal("next interval suppressed")
	}
}
