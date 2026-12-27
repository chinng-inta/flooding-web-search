package node

import (
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/oklog/ulid/v2"
)

func TestPeersAndRejectionsOverview(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	q, _ := makeNode(t, "Q", true, true, 0)
	b, _ := makeNode(t, "B", false, true, 0)
	connect(p, q)
	connect(b, p)
	seen := map[string]Peer{}
	for _, peer := range p.Peers() {
		seen[peer.PeerID] = peer
	}
	if len(seen) != 2 || !seen[q.PeerID].Public || seen[q.PeerID].Standing != "" || seen[b.PeerID].Standing != "newcomer" || seen[b.PeerID].ProtocolVersion != "3.0" || time.Since(seen[b.PeerID].ConnectedAt) > time.Minute {
		t.Fatalf("%+v", seen)
	}
	c := &replyConn{sent: make(chan protocol.Message, 64)}
	p.OnConnect(c)
	p.OnDisconnect(c, nil)
	if len(p.Peers()) != 2 || len(p.since) != 2 {
		t.Fatal("切断した相手が残る")
	}
	for range p.Config.Limits.Burst + 3 {
		p.OnMessage(c, protocol.Message{Type: "query", QueryID: ulid.Make().String(), TopK: 1, Deadline: time.Now().Add(time.Second)})
	}
	transport.Reject(p, "not_admitted")
	r := p.Rejections()
	if r.Queries["invalid_query"] != uint64(p.Config.Limits.Burst) || r.Queries["rate_limit"] != 3 || r.Connections["not_admitted"] != 1 {
		t.Fatalf("%+v", r)
	}
}
