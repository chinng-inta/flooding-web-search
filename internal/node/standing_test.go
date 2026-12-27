package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/admission"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/oklog/ulid/v2"
)

// promoteは、期間と成功数の条件を満たした配下ピアの記録を作る。
func promote(n *Node, peer string) {
	now := time.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.standings[peer] = &standing{First: now.Add(-2 * config.NewcomerPeriod), Last: now, Decayed: now, Successes: config.NewcomerSuccesses, Good: config.NewcomerSuccesses}
}
func newPeerID(t *testing.T) string {
	t.Helper()
	id, e := testIdentity()
	if e != nil {
		t.Fatal(e)
	}
	return id.PeerID()
}
func attach(n *Node, peer, address, addressRange string) *testConn {
	c := newTestConn(ulid.Make().String(), peer, false)
	c.info.Address, c.info.AddressRange = address, addressRange
	n.OnConnect(c)
	return c
}
func pick(n *Node) map[string]bool {
	out := map[string]bool{}
	for _, ch := range n.targets(&job{q: protocol.Message{QueryID: ulid.Make().String()}, origin: true}) {
		out[ch.conn.Info().PeerID] = true
	}
	return out
}

func TestMassFakePeersStayInNewcomerSlots(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	honest := map[string]bool{}
	for i := 0; i < 10; i++ {
		id := newPeerID(t)
		honest[id] = true
		attach(p, id, fmt.Sprintf("198.51.%d.1", i), fmt.Sprintf("198.51.%d.0/24", i))
		promote(p, id)
	}
	// アドレス範囲をすべて変えた、攻撃側に最も有利な条件。
	for i := 0; i < 300; i++ {
		attach(p, newPeerID(t), fmt.Sprintf("10.%d.%d.1", i/256, i%256), fmt.Sprintf("10.%d.%d.0/24", i/256, i%256))
	}
	for i := 0; i < 200; i++ {
		fake, good := 0, 0
		for id := range pick(p) {
			if honest[id] {
				good++
			} else {
				fake++
			}
		}
		if good != len(honest) || fake != config.NewcomerPushDown {
			t.Fatalf("実績のあるピア=%d 偽ピア=%d", good, fake)
		}
	}
}

func TestNewcomersCannotSqueezeEstablishedPeersInSameRange(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	honest := newPeerID(t)
	attach(p, honest, "192.0.2.1", "192.0.2.0/24")
	promote(p, honest)
	for i := 0; i < 50; i++ {
		attach(p, newPeerID(t), "192.0.2.2", "192.0.2.0/24")
	}
	for i := 0; i < 100; i++ {
		got := pick(p)
		if !got[honest] || len(got) != config.PushDownPerRange {
			t.Fatalf("honest=%v 件数=%d", got[honest], len(got))
		}
	}
}

func TestNewcomerReservationWithFullEstablishedPeers(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	established := map[string]bool{}
	for i := 0; i < 40; i++ {
		id := newPeerID(t)
		attach(p, id, "", "")
		if i < 30 {
			promote(p, id)
			established[id] = true
		}
	}
	got := pick(p)
	count := 0
	for id := range got {
		if established[id] {
			count++
		}
	}
	if len(got) != config.MaxPushDown || count != config.MaxPushDown-config.NewcomerPushDown {
		t.Fatalf("合計=%d 実績あり=%d", len(got), count)
	}
}

func TestVettedPeersSkipNewcomerAndRangeCaps(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	c := p.Config
	for i := 0; i < 10; i++ {
		id := newPeerID(t)
		c.TrustedRelays = append(c.TrustedRelays, id)
		attach(p, id, "192.0.2.1", "192.0.2.0/24")
	}
	p.Admission = admission.Configured(c)
	if got := pick(p); len(got) != 10 {
		t.Fatalf("件数=%d", len(got))
	}
}

func TestPromotionNeedsBothPeriodAndSuccesses(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	id := newPeerID(t)
	info := attach(p, id, "", "").Info()
	now := time.Now()
	check := func(at time.Time, want tier) {
		t.Helper()
		p.mu.Lock()
		defer p.mu.Unlock()
		if got := p.tierOf(id, at); got != want {
			t.Fatalf("tier=%v want=%v", got, want)
		}
	}
	check(now.Add(config.NewcomerPeriod+time.Minute), tierNewcomer)
	for i := 0; i < config.NewcomerSuccesses; i++ {
		p.recordOutcome(info, true, now)
	}
	check(now, tierNewcomer)
	check(now.Add(config.NewcomerPeriod+time.Minute), tierEstablished)
}

func TestPoorStandingSurvivesReconnectAndFades(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	id := newPeerID(t)
	c := attach(p, id, "", "")
	promote(p, id)
	now := time.Now()
	for i := 0; i < 20; i++ {
		p.recordOutcome(c.Info(), false, now)
	}
	p.OnDisconnect(c, nil)
	attach(p, id, "", "")
	p.mu.Lock()
	defer p.mu.Unlock()
	if got := p.tierOf(id, now); got != tierPoor {
		t.Fatalf("つなぎ直しで減点が消えた: %v", got)
	}
	if got := p.tierOf(id, now.Add(6*config.StandingHalfLife)); got != tierEstablished {
		t.Fatalf("減点が薄まらない: %v", got)
	}
}

func TestPoorPeersYieldToOtherNewcomers(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	poor := attach(p, newPeerID(t), "", "")
	for i := 0; i < 5; i++ {
		p.recordOutcome(poor.Info(), false, time.Now())
	}
	if !pick(p)[poor.Info().PeerID] {
		t.Fatal("空き枠があるのに回復の機会がない")
	}
	for i := 0; i < config.NewcomerPushDown; i++ {
		attach(p, newPeerID(t), "", "")
	}
	for i := 0; i < 50; i++ {
		if pick(p)[poor.Info().PeerID] {
			t.Fatal("応答しないピアが新しい参加者の枠を使った")
		}
	}
}

func outcomes(n *Node, peer string) (good, bad float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.standings[peer]
	return s.Good, s.Bad
}

func TestSearchRecordsOutcomes(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	fast, _ := makeNode(t, "F", false, true, 0)
	slow, _ := makeNode(t, "S", false, true, 10*time.Second)
	connect(p, fast)
	connect(p, slow)
	// 要求元が短い期限を選んだだけの時間切れは、相手の失敗に数えない。
	if _, e := p.Search(context.Background(), "search", Options{Timeout: 100 * time.Millisecond}); e != nil {
		t.Fatal(e)
	}
	if good, _ := outcomes(p, fast.PeerID); good < 0.9 {
		t.Fatalf("成功を記録していない: %v", good)
	}
	if _, bad := outcomes(p, slow.PeerID); bad != 0 {
		t.Fatalf("短い期限で減点した: %v", bad)
	}
	if _, e := p.Search(context.Background(), "search", Options{Timeout: config.StandingMinTimeout + 200*time.Millisecond}); e != nil {
		t.Fatal(e)
	}
	if _, bad := outcomes(p, slow.PeerID); bad < 0.9 {
		t.Fatalf("時間切れを記録していない: %v", bad)
	}
}

func TestInvalidResultIsRecorded(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	c := attach(p, newPeerID(t), "", "")
	go func() {
		q := <-c.messages
		p.OnMessage(c, protocol.Message{Type: "result", QueryID: q.QueryID, From: p.PeerID})
	}()
	if _, e := p.Search(context.Background(), "search", Options{Timeout: 500 * time.Millisecond}); e != nil {
		t.Fatal(e)
	}
	if _, bad := outcomes(p, c.Info().PeerID); bad < 0.9 {
		t.Fatalf("不正な結果を記録していない: %v", bad)
	}
}

func TestStandingsPersistAndRejectBrokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "standings.json")
	p, _ := makeNode(t, "P", true, true, 0)
	id := newPeerID(t)
	if e := p.LoadStandings(path); e != nil {
		t.Fatalf("初回起動: %v", e)
	}
	attach(p, id, "", "")
	promote(p, id)
	if e := p.SaveStandings(path); e != nil {
		t.Fatal(e)
	}
	restarted, _ := makeNode(t, "P2", true, true, 0)
	if e := restarted.LoadStandings(path); e != nil {
		t.Fatal(e)
	}
	restarted.mu.Lock()
	got := restarted.tierOf(id, time.Now())
	restarted.mu.Unlock()
	if got != tierEstablished {
		t.Fatalf("再起動で実績が消えた: %v", got)
	}
	if e := os.WriteFile(path, []byte("{"), 0o600); e != nil {
		t.Fatal(e)
	}
	if e := restarted.LoadStandings(path); e == nil {
		t.Fatal("壊れたファイルを受理")
	}
}

func TestDisposableKeysCannotEvictUsefulStandings(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	connected := attach(p, newPeerID(t), "", "").Info().PeerID
	useful := newPeerID(t)
	promote(p, useful)
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := 0; i < config.StandingCapacity*2; i++ {
		p.standingFor(fmt.Sprint("fake-", i), now.Add(time.Duration(i)))
	}
	if len(p.standings) > config.StandingCapacity || p.standings[useful] == nil || p.standings[connected] == nil {
		t.Fatalf("件数=%d 実績=%v 接続中=%v", len(p.standings), p.standings[useful], p.standings[connected])
	}
}

func TestAddressRateSharedAcrossKeys(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	accepted := 0
	for i := 0; i < 500; i++ {
		if p.consumeAddressRate(transport.Info{PeerID: fmt.Sprint("key-", i), Address: "192.0.2.1"}, now) {
			accepted++
		}
	}
	if want := config.QueryBurst * config.AddressRateMultiplier; accepted != want {
		t.Fatalf("受理=%d 期待=%d", accepted, want)
	}
	if !p.consumeAddressRate(transport.Info{PeerID: "other", Address: "192.0.2.2"}, now) {
		t.Fatal("別アドレスを巻き込んだ")
	}
	p.Config.Limits.RateCapacity = len(p.addressRates)
	accepted = 0
	for i := 0; i < 500; i++ {
		if p.consumeAddressRate(transport.Info{PeerID: "x", Address: fmt.Sprint("new-", i)}, now) {
			accepted++
		}
	}
	if want := config.QueryBurst * config.AddressRateMultiplier; accepted != want {
		t.Fatalf("表の満杯時に制限が外れた: %d", accepted)
	}
}

func TestSilentPeerIsRecordedAsFailure(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	c := attach(p, newPeerID(t), "", "") // 要求を受け取るだけで応答しない。
	if _, e := p.Search(context.Background(), "search", Options{Timeout: config.StandingMinTimeout + 100*time.Millisecond}); e != nil {
		t.Fatal(e)
	}
	if _, bad := outcomes(p, c.Info().PeerID); bad < 0.9 {
		t.Fatalf("無応答を記録していない: %v", bad)
	}
}
