package node

import (
	"sort"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/protocol"
)

// Peerは接続中の相手1件の状態。接続元アドレスは載せない。
type Peer struct {
	PeerID          string    `json:"peer_id"`
	Public          bool      `json:"public"`
	Serve           bool      `json:"serve"`
	Direction       string    `json:"direction"` // inbound = 相手から、outbound = 自分から
	ConnectedAt     time.Time `json:"connected_at"`
	ProtocolVersion string    `json:"protocol_version"`
	Features        []string  `json:"features"`
	// Standingは押し下げ先を選ぶときの区分（ADR-0007）。配下のピアだけに付く。
	Standing string `json:"standing,omitempty"`
}

// Peersは接続中の相手をpeer_id順に返す。
func (n *Node) Peers() []Peer {
	names := map[tier]string{tierNewcomer: "newcomer", tierEstablished: "established", tierPoor: "poor"}
	now := time.Now()
	n.mu.Lock()
	out := make([]Peer, 0, len(n.conns))
	for id, c := range n.conns {
		info := c.Info()
		// 版は完全一致でなければ接続できないため、相手の通信仕様の版は自分と同じ。
		p := Peer{PeerID: info.PeerID, Public: info.Role.Public, Serve: info.Role.Serve, Direction: "inbound", ConnectedAt: n.since[id].UTC(), ProtocolVersion: protocol.Version, Features: append([]string{}, info.Features...)}
		if info.Outbound {
			p.Direction = "outbound"
		}
		if !info.Role.Public && n.tracked(info) {
			p.Standing = names[n.tierOf(info.PeerID, now)]
		}
		out = append(out, p)
	}
	n.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].PeerID < out[j].PeerID })
	return out
}

// Rejectionsは起動後の拒否数を理由別に返す。
type Rejections struct {
	// Queriesは受信した検索要求、Connectionsは接続、Framesは捨てた個々のメッセージ。
	Queries     map[string]uint64 `json:"queries"`
	Connections map[string]uint64 `json:"connections"`
	Frames      map[string]uint64 `json:"frames"`
}

func (n *Node) Rejections() Rejections {
	out := Rejections{map[string]uint64{}, map[string]uint64{}, map[string]uint64{}}
	families, _ := n.Metrics.Registry.Gather()
	for _, f := range families {
		var into map[string]uint64
		switch f.GetName() {
		case "fws_query_rejections_total":
			into = out.Queries
		case "fws_connection_rejections_total":
			into = out.Connections
		case "fws_transport_frames_total":
			into = out.Frames
		default:
			continue
		}
		for _, m := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			if stage, ok := labels["stage"]; ok && stage != "dropped" && stage != "rejected" {
				continue
			}
			into[labels["reason"]] += uint64(m.GetCounter().GetValue())
		}
	}
	return out
}

// OnConnectionRejectedはtransportが断った接続を数える。
func (n *Node) OnConnectionRejected(reason string) {
	n.Metrics.ConnectionRejections.WithLabelValues(reason).Inc()
}
