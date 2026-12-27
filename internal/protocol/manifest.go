package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/index"
)

// 用途ごとの固定文字列。別の用途の署名やハッシュを流用できないようにする。
const (
	queryHashTag = "fws/query/v1\x00"
	hitHashTag   = "fws/result-hit/v1\x00"
	manifestTag  = "fws/result-manifest/v1\x00"
)

// Hitは通信に載せる結果。全フィールドを結果のハッシュに含める。
// フィールドを足すときはhashにも足し、protocol_versionを上げる。
type Hit struct {
	URL          string   `json:"url"`
	CanonicalURL string   `json:"canonical_url,omitempty"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Rank         int      `json:"rank"`
	Lang         string   `json:"lang,omitempty"`
	Categories   []string `json:"categories,omitempty"`
}

// HitsFromIndexは索引の順序で1から順位を付ける。索引のscoreはピア間で比べられないので載せない。
func HitsFromIndex(hits []index.Hit) []Hit {
	out := make([]Hit, len(hits))
	for i, h := range hits {
		out[i] = Hit{URL: h.URL, CanonicalURL: h.CanonicalURL, Title: h.Title, Description: h.Description, Rank: i + 1, Lang: h.Lang, Categories: h.Categories}
	}
	return out
}

func (h Hit) IndexHit() index.Hit {
	return index.Hit{URL: h.URL, CanonicalURL: h.CanonicalURL, Title: h.Title, Description: h.Description, Rank: h.Rank, Lang: h.Lang, Categories: h.Categories}
}

// Manifestは出所ピアが返す全結果のハッシュを順位の順に並べ、1回だけ署名した目録。
type Manifest struct {
	Hashes []string `json:"hashes"`
	Sig    string   `json:"sig"`
}

// encoderは長さつきの項目を並べる。JSONの書式の違いに左右されない。
type encoder []byte

func (e *encoder) number(n int) { *e = binary.BigEndian.AppendUint32(*e, uint32(n)) }
func (e *encoder) text(s string) {
	e.number(len(s))
	*e = append(*e, s...)
}
func (e *encoder) list(items []string) {
	e.number(len(items))
	for _, s := range items {
		e.text(s)
	}
}

func (h Hit) hash() [sha256.Size]byte {
	e := encoder(hitHashTag)
	e.number(h.Rank)
	for _, s := range []string{h.URL, h.CanonicalURL, h.Title, h.Description, h.Lang} {
		e.text(s)
	}
	e.list(h.Categories)
	return sha256.Sum256(e)
}

func queryHash(q Message) [sha256.Size]byte {
	e := encoder(queryHashTag)
	e.text(q.Q)
	e.number(q.TopK)
	e.list(q.Filters.Lang)
	e.list(q.Filters.Categories)
	return sha256.Sum256(e)
}

// 中継で変わるvia_hops、残りホップ数、期限は含めない。
func manifestPayload(q Message, signer ed25519.PublicKey, hashes [][sha256.Size]byte) []byte {
	e := encoder(manifestTag)
	e.text(q.QueryID)
	condition := queryHash(q)
	e = append(e, condition[:]...)
	e = append(e, signer...)
	e.number(len(hashes))
	for _, h := range hashes {
		e = append(e, h[:]...)
	}
	return e
}

func validText(items ...string) bool {
	return !slices.ContainsFunc(items, func(s string) bool { return !utf8.ValidString(s) })
}

// SignHitsは全結果の目録に署名する。JSONで置き換わる不正なUTF-8は、署名と内容が食い違うので拒否する。
func SignHits(id *identity.Identity, q Message, hits []Hit) (*Manifest, error) {
	if len(hits) == 0 || len(hits) > q.TopK {
		return nil, fmt.Errorf("署名する結果の件数が不正です")
	}
	hashes := make([][sha256.Size]byte, len(hits))
	m := &Manifest{Hashes: make([]string, len(hits))}
	for i, h := range hits {
		if h.Rank != i+1 {
			return nil, fmt.Errorf("結果の順位が連番ではありません")
		}
		if !validText(h.URL, h.CanonicalURL, h.Title, h.Description, h.Lang) || !validText(h.Categories...) {
			return nil, fmt.Errorf("結果に不正なUTF-8があります: 順位%d", h.Rank)
		}
		hashes[i] = h.hash()
		m.Hashes[i] = base64.StdEncoding.EncodeToString(hashes[i][:])
	}
	m.Sig = id.Sign(manifestPayload(q, id.Key.Public().(ed25519.PublicKey), hashes))
	return m, nil
}

// VerifiedManifestは、自分が持つ検索条件と出所の鍵で署名を確かめた目録。
type VerifiedManifest struct {
	source *Manifest
	hashes [][sha256.Size]byte
}

func (m *Manifest) Verify(q Message, from string) (*VerifiedManifest, error) {
	if m == nil || len(m.Hashes) == 0 || len(m.Hashes) > q.TopK {
		return nil, fmt.Errorf("目録がないか、件数が不正です")
	}
	key, e := identity.ParsePeerID(from)
	if e != nil {
		return nil, e
	}
	v := &VerifiedManifest{source: m, hashes: make([][sha256.Size]byte, len(m.Hashes))}
	for i, s := range m.Hashes {
		raw, e := identity.DecodeCanonical(s, sha256.Size)
		if e != nil {
			return nil, e
		}
		copy(v.hashes[i][:], raw)
	}
	if !identity.Verify(from, manifestPayload(q, key, v.hashes), m.Sig) {
		return nil, fmt.Errorf("目録の署名が一致しません")
	}
	return v, nil
}

// Coversは、同じ目録と署名が届いた場合に署名の再検証を省けるかを返す。
func (v *VerifiedManifest) Covers(m *Manifest) bool {
	return v != nil && m != nil && v.source.Sig == m.Sig && slices.Equal(v.source.Hashes, m.Hashes)
}

// SameContentは、署名の違いを除いて目録の内容が同じかを返す。
func (v *VerifiedManifest) SameContent(o *VerifiedManifest) bool {
	return slices.Equal(v.hashes, o.hashes)
}

// Lenは出所ピアが返すと宣言した件数。
func (v *VerifiedManifest) Len() int { return len(v.hashes) }

// Matchは、届いた結果のハッシュが目録の該当する順位と一致するかを確かめる。
func (v *VerifiedManifest) Match(hits []Hit) error {
	for _, h := range hits {
		if h.Rank < 1 || h.Rank > len(v.hashes) || h.hash() != v.hashes[h.Rank-1] {
			return fmt.Errorf("結果が目録と一致しません: 順位%d", h.Rank)
		}
	}
	return nil
}
