package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

// standingは、直接つながる検索対象の配下ピアと公開ピアの手元の記録。他のピアとは共有しない。
// 押し下げ先の選択に使うのは配下ピアの記録だけ。公開ピアの記録は転送先の選択に使わない（ADR-0008）。
type standing struct {
	First     time.Time `json:"first"`
	Last      time.Time `json:"last"`
	Successes int       `json:"successes"` // 昇格の判定用。減衰しない。
	Good      float64   `json:"good"`      // 直近の成否。時間とともに薄める。
	Bad       float64   `json:"bad"`
	Decayed   time.Time `json:"decayed"`
}

type tier int

const (
	tierNewcomer tier = iota
	tierEstablished
	tierPoor
)

func (s *standing) decay(now time.Time) {
	if elapsed := now.Sub(s.Decayed); elapsed > 0 {
		factor := math.Exp2(-float64(elapsed) / float64(config.StandingHalfLife))
		s.Good *= factor
		s.Bad *= factor
	}
	s.Decayed = now
}

// 以下のメソッドはnode.muを保持して呼ぶ。

func (n *Node) tracked(info transport.Info) bool {
	return info.Role.Public || n.Config.Public && info.Role.Serve
}

func (n *Node) standingFor(peer string, now time.Time) *standing {
	s := n.standings[peer]
	if s == nil {
		if len(n.standings) >= config.StandingCapacity && !n.evictStanding(now) {
			return nil
		}
		s = &standing{First: now, Decayed: now}
		n.standings[peer] = s
	}
	s.Last = now
	n.standingsDirty = true
	return s
}

// 接続中の記録は消さない。使い捨ての鍵で実績のある記録を押し出せないよう、成功の少ないものから消す。
func (n *Node) evictStanding(now time.Time) bool {
	connected := make(map[string]bool, len(n.conns))
	for _, c := range n.conns {
		connected[c.Info().PeerID] = true
	}
	victim := ""
	for peer, s := range n.standings {
		if connected[peer] {
			continue
		}
		if now.Sub(s.Last) >= config.StandingTTL {
			victim = peer
			break
		}
		v := n.standings[victim]
		if v == nil || s.Successes < v.Successes || s.Successes == v.Successes && s.Last.Before(v.Last) {
			victim = peer
		}
	}
	if victim == "" {
		return false
	}
	delete(n.standings, victim)
	return true
}

func (n *Node) tierOf(peer string, now time.Time) tier {
	if n.Admission.Vetted(peer) {
		return tierEstablished
	}
	s := n.standings[peer]
	if s == nil {
		return tierNewcomer
	}
	s.decay(now)
	if s.Bad >= config.StandingMinFailures && s.Bad > (s.Good+s.Bad)*config.StandingFailureRatio {
		return tierPoor
	}
	a := n.Config.Admission
	if now.Sub(s.First) >= a.NewcomerPeriod && s.Successes >= a.NewcomerSuccesses {
		return tierEstablished
	}
	return tierNewcomer
}

// recordOutcomeは直接つながる相手の応答を記録する。自分でmuを取る。
func (n *Node) recordOutcome(info transport.Info, ok bool, now time.Time) {
	if !n.tracked(info) {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.standingFor(info.PeerID, now)
	if s == nil {
		return
	}
	s.decay(now)
	if ok {
		s.Good++
		s.Successes = min(s.Successes+1, config.MaxStat)
	} else {
		s.Bad++
	}
}

// pushTargetsは順序付きの候補から押し下げ先を選ぶ。鍵やアドレスを増やしても、
// 新しい参加者は決めた枠を、同じアドレス範囲は上限を超えられない。
func (n *Node) pushTargets(candidates []transport.Conn, now time.Time) []transport.Conn {
	limit := n.Config.Limits.PushDown
	reserved := min(n.Config.Limits.NewcomerPushDown, limit)
	if reserved > 1 {
		// max_push_downを小さくしても、実績のあるピアの枠を半分以上残す。
		reserved = min(reserved, max(1, limit/2))
	}
	tiers := map[tier][]transport.Conn{}
	n.mu.Lock()
	for _, c := range candidates {
		t := n.tierOf(c.Info().PeerID, now)
		tiers[t] = append(tiers[t], c)
	}
	n.mu.Unlock()
	var out []transport.Conn
	ranges := map[string]int{}
	// takeは最大count件を選び、アドレス範囲の上限で選べなかったものを除いた残りを返す。
	take := func(from []transport.Conn, count int) (int, []transport.Conn) {
		taken := 0
		for i, c := range from {
			if taken >= count || len(out) >= limit {
				return taken, from[i:]
			}
			info := c.Info()
			if info.AddressRange != "" && !n.Admission.Vetted(info.PeerID) {
				if ranges[info.AddressRange] >= n.Config.Limits.PushDownPerRange {
					n.Metrics.PushDownSkipped.WithLabelValues("address_range").Inc()
					continue
				}
				ranges[info.AddressRange]++
			}
			out = append(out, c)
			taken++
		}
		return taken, nil
	}
	_, established := take(tiers[tierEstablished], limit-reserved)
	used, waiting := take(tiers[tierNewcomer], reserved)
	_, established = take(established, limit)
	_, poor := take(tiers[tierPoor], reserved-used)
	n.Metrics.PushDownSkipped.WithLabelValues("newcomer_slots").Add(float64(len(waiting)))
	n.Metrics.PushDownSkipped.WithLabelValues("poor_standing").Add(float64(len(poor)))
	n.Metrics.PushDownSkipped.WithLabelValues("push_down_limit").Add(float64(len(established)))
	return out
}

// consumeAddressRateは鍵を替えても逃れられない、接続元アドレス単位の受信制限。
func (n *Node) consumeAddressRate(info transport.Info, now time.Time) bool {
	if info.Address == "" || n.configuredPeer(info.PeerID) {
		return true
	}
	l := n.Config.Limits
	rate, burst := l.AddressRate, float64(l.AddressBurst)
	if rate == 0 {
		rate = l.Rate * config.AddressRateMultiplier
	}
	if burst == 0 {
		burst = float64(l.Burst * config.AddressRateMultiplier)
	}
	b := n.addressRates[info.Address]
	if b == nil {
		if len(n.addressRates) >= l.RateCapacity {
			// 満杯時は共有枠を使い、表を溢れさせて制限を外せないようにする。
			if n.fallbackAddress == nil {
				n.fallbackAddress = &bucket{tokens: burst, last: now}
			}
			b = n.fallbackAddress
		} else {
			b = &bucket{tokens: burst, last: now}
			n.addressRates[info.Address] = b
		}
	}
	b.tokens = min(burst, b.tokens+max(0, now.Sub(b.last).Seconds())*rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type standingFile struct {
	Version int                  `json:"version"`
	Peers   map[string]*standing `json:"peers"`
}

// LoadStandingsは前回の記録を読む。ファイルがない場合は空で始める。
func (n *Node) LoadStandings(path string) error {
	raw, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	var f standingFile
	if e = json.Unmarshal(raw, &f); e != nil {
		return e
	}
	if f.Version != 1 {
		return fmt.Errorf("未対応の記録形式です: version=%d", f.Version)
	}
	now := time.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	for peer, s := range f.Peers {
		if _, e := identity.ParsePeerID(peer); e != nil || s == nil || s.Successes < 0 || s.Good < 0 || s.Bad < 0 || now.Sub(s.Last) >= config.StandingTTL || len(n.standings) >= config.StandingCapacity {
			continue
		}
		n.standings[peer] = s
	}
	return nil
}

// SaveStandingsは変更があった場合だけ、途中で壊れないよう別名で書いてから置き換える。
func (n *Node) SaveStandings(path string) error {
	n.mu.Lock()
	if !n.standingsDirty {
		n.mu.Unlock()
		return nil
	}
	raw, e := json.Marshal(standingFile{Version: 1, Peers: n.standings})
	n.standingsDirty = false
	n.mu.Unlock()
	if e == nil {
		e = replaceFile(path, raw)
	}
	if e != nil {
		n.mu.Lock()
		n.standingsDirty = true
		n.mu.Unlock()
	}
	return e
}

func replaceFile(path string, raw []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
	if e == nil {
		e = f.Sync()
	}
	if closed := f.Close(); e == nil {
		e = closed
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
