// Package relaysは、配布物に入れる公開中継の一覧。docs/getting-started.mdの表と同じ内容にする。
package relays

import (
	_ "embed"
	"encoding/json"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

//go:embed relays.json
var raw []byte

// Relayは公開中継1台。Roleはmainか、予告なく止まることがあるreserve。
type Relay struct {
	ID       string `json:"id"`
	Role     string `json:"role"`
	URL      string `json:"url"`
	PeerID   string `json:"peer_id"`
	AuthMode string `json:"auth_mode"`
}

var all = func() []Relay {
	var list []Relay
	if e := json.Unmarshal(raw, &list); e != nil {
		panic(e)
	}
	return list
}()

// Allは一覧の写しを返す。
func All() []Relay { return append([]Relay(nil), all...) }

// Peerは接続先の設定の形にする。
func (r Relay) Peer() config.Peer {
	return config.Peer{URL: r.URL, PeerID: r.PeerID, AuthMode: r.AuthMode}
}
