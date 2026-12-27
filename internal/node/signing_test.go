package node

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/oklog/ulid/v2"
)

// 試験で作った鍵。peer_idから署名できるようにする。
var testKeys sync.Map

func testIdentity() (*identity.Identity, error) {
	id, e := identity.Generate()
	if e == nil {
		testKeys.Store(id.PeerID(), id)
	}
	return id, e
}

// signedは、m.Fromの鍵で全結果の目録を作り、mに付けて返す。
func signed(t *testing.T, q, m protocol.Message) protocol.Message {
	t.Helper()
	id, ok := testKeys.Load(m.From)
	if !ok {
		t.Fatalf("試験用の鍵がありません: %s", m.From)
	}
	manifest, e := protocol.SignHits(id.(*identity.Identity), q, m.Hits)
	if e != nil {
		t.Fatal(e)
	}
	m.Manifest = manifest
	return m
}

// 分割の計算が実際のJSONの長さと一致し、上限いっぱいまで詰めることを確かめる。
func TestLocalSplitSizeMatchesJSON(t *testing.T) {
	b, _ := makeNode(t, "B", false, true, 0)
	p, _ := makeNode(t, "P", true, true, 0)
	b.Index = &listIndex{fakeIndex: fakeIndex{peer: "B"}, count: 20, description: strings.Repeat("<説&\u2028\"", 20)}
	b.Config.Limits.Rate, b.Config.Limits.Burst = 1e6, 1e6
	c := newTestConn("p", p.PeerID, true)
	b.OnConnect(c)
	size := func(m protocol.Message) int {
		m.WireBytes = 0
		raw, e := json.Marshal(m)
		if e != nil {
			t.Fatal(e)
		}
		return len(raw)
	}
	exact := 0
	for limit := 5000; limit < 5800; limit++ {
		b.Config.Limits.ResultBytes = limit + config.ResultRelayHeadroom
		b.OnMessage(c, protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "x", TopK: 20, Deadline: time.Now().Add(5 * time.Second)})
		var got []protocol.Message
		for m := range c.messages {
			if m.Type != "result" {
				if m.Type != "done" || m.Stats.Failed+m.Stats.Rejected != 0 {
					t.Fatalf("limit=%d: %+v", limit, m)
				}
				break
			}
			got = append(got, m)
		}
		total := 0
		for i, m := range got {
			total += len(m.Hits)
			if n := size(m); n > limit {
				t.Fatalf("limit=%d: %dバイト", limit, n)
			} else if n == limit {
				exact++
			}
			if i+1 < len(got) {
				m.Hits = append(append([]protocol.Hit{}, m.Hits...), got[i+1].Hits[0])
				if n := size(m); n <= limit {
					t.Fatalf("limit=%d: 次の1件も入るのに分割した（%dバイト）", limit, n)
				}
			}
		}
		if len(got) < 2 || total != 20 {
			t.Fatalf("limit=%d: messages=%d hits=%d", limit, len(got), total)
		}
	}
	if exact == 0 {
		t.Fatal("上限ちょうどの場合を確かめていません")
	}
}
