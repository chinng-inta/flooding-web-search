package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Identity struct{ Key ed25519.PrivateKey }

func Generate() (*Identity, error) {
	_, k, e := ed25519.GenerateKey(rand.Reader)
	return &Identity{Key: k}, e
}
func LoadOrCreate(path string) (*Identity, error) {
	b, e := os.ReadFile(path)
	if e == nil {
		if len(b) != ed25519.SeedSize {
			return nil, fmt.Errorf("秘密鍵seedの長さが不正です")
		}
		return &Identity{ed25519.NewKeyFromSeed(b)}, nil
	}
	if !os.IsNotExist(e) {
		return nil, e
	}
	id, e := Generate()
	if e != nil {
		return nil, e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return nil, e
	}
	_, e = f.Write(id.Key.Seed())
	closeErr := f.Close()
	if e != nil {
		return nil, e
	}
	return id, closeErr
}
func (i *Identity) PeerID() string {
	return "ed25519:" + base64.StdEncoding.EncodeToString(i.Key.Public().(ed25519.PublicKey))
}
func Nonce() (string, error) {
	b := make([]byte, 32)
	_, e := rand.Read(b)
	return base64.StdEncoding.EncodeToString(b), e
}

// DecodeCanonicalは長さが一致する正規形のbase64だけを受理する。
func DecodeCanonical(s string, size int) ([]byte, error) {
	b, e := base64.StdEncoding.Strict().DecodeString(s)
	if e != nil || len(b) != size || base64.StdEncoding.EncodeToString(b) != s {
		return nil, fmt.Errorf("base64が正規形ではありません")
	}
	return b, nil
}
func ParsePeerID(peer string) (ed25519.PublicKey, error) {
	if !strings.HasPrefix(peer, "ed25519:") {
		return nil, fmt.Errorf("peer_idが不正です")
	}
	b, e := DecodeCanonical(strings.TrimPrefix(peer, "ed25519:"), ed25519.PublicKeySize)
	return ed25519.PublicKey(b), e
}
func ValidNonce(n string) bool { _, e := DecodeCanonical(n, 32); return e == nil }

type transcript struct {
	Type        string   `json:"type"`
	Version     string   `json:"protocol_version"`
	ServerNonce string   `json:"server_nonce"`
	ClientNonce string   `json:"client_nonce"`
	Signer      string   `json:"signer"`
	Audience    string   `json:"audience"`
	Role        any      `json:"role"`
	Features    []string `json:"features"`
	AuthMode    string   `json:"auth_mode"`
	Binding     string   `json:"binding"`
}

func handshakePayload(kind, version, nonce, clientNonce, signer, audience string, role any, features []string, binding string) []byte {
	if features == nil {
		features = []string{} // 省略と空の一覧を同じ署名対象にする。
	}
	mode := "tls_exporter"
	if binding == "plaintext-development" {
		mode = "development"
	}
	if binding == "trusted-proxy-v1" {
		mode = "trusted_proxy"
	}
	b, _ := json.Marshal(transcript{kind, version, nonce, clientNonce, signer, audience, role, features, mode, binding})
	return append([]byte("fws/handshake/v3\x00"), b...)
}
func (i *Identity) SignHandshake(kind, version, nonce, clientNonce, audience string, role any, features []string, binding string) string {
	return i.Sign(handshakePayload(kind, version, nonce, clientNonce, i.PeerID(), audience, role, features, binding))
}

// Signは用途を示す固定文字列で始まるpayloadにだけ使う。
func (i *Identity) Sign(payload []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(i.Key, payload))
}
func VerifyHandshake(peer, kind, version, nonce, clientNonce, audience string, role any, features []string, binding, sig string) bool {
	return Verify(peer, handshakePayload(kind, version, nonce, clientNonce, peer, audience, role, features, binding), sig)
}
func Verify(peer string, payload []byte, sig string) bool {
	k, e := ParsePeerID(peer)
	if e != nil {
		return false
	}
	s, e := DecodeCanonical(sig, ed25519.SignatureSize)
	return e == nil && ed25519.Verify(k, payload, s)
}
