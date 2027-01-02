package ws

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

// httpErrorは、WebSocketに切り替わる前に相手がHTTPで断ったことを表す。
type httpError struct {
	status int
	err    error
}

func (e *httpError) Error() string { return e.err.Error() }
func (e *httpError) Unwrap() error { return e.err }

// refusedErrorは、つないだ相手が理由を付けて閉じたことを表す。
type refusedError struct{ *policyError }

func (e *refusedError) Unwrap() error { return e.policyError }

var versionText = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,16}$`)

// refusalNamesは、画面に出してよい拒否の理由。相手が送った文字列をそのまま出さない。
var refusalNames = map[string]bool{"protocol_version": true, "not_admitted": true, "hello_authentication": true, "untrusted_public_peer": true, "untrusted_connection_limit": true, "frame_rate_limit": true}

// classifyは、失敗を画面に出せる理由に直す。
func classify(e error) transport.DialStatus {
	s := transport.DialStatus{State: transport.DialRetrying, Reason: transport.DialDisconnected}
	var refused *refusedError
	var policy *policyError
	var status *httpError
	var verify *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var host x509.HostnameError
	var invalid x509.CertificateInvalidError
	switch {
	case e == nil:
	case errors.As(e, &refused):
		s.Reason = transport.DialRefused
		if refusalNames[refused.reason] {
			s.Detail = refused.reason
		}
	case errors.As(e, &policy):
		switch policy.reason {
		case "protocol_version":
			s.Reason = transport.DialVersion
			if versionText.MatchString(policy.remote) {
				s.RemoteVersion = policy.remote
			}
		case "auth_mode":
			s.Reason = transport.DialAuthMode
		case "peer_id_mismatch":
			s.Reason = transport.DialPeerID
		case "challenge_authentication", "ack_authentication":
			s.Reason = transport.DialIdentity
		case "self_connection":
			s.Reason = transport.DialInvalid
		}
	case errors.Is(e, errInvalidPeer):
		s.Reason = transport.DialInvalid
	case errors.Is(e, errDuplicateConnection):
		s.Reason = transport.DialDuplicate
	case errors.As(e, &verify) || errors.As(e, &authority) || errors.As(e, &host) || errors.As(e, &invalid):
		s.Reason = transport.DialCertificate
	case errors.As(e, &status):
		// 中継が混んでいるか止める途中なら断られた、ほかは別のサーバーが答えたとみなす。
		s.Reason = transport.DialUnreachable
		if status.status == http.StatusTooManyRequests || status.status == http.StatusForbidden {
			s.Reason = transport.DialRefused
		}
	case errors.Is(e, errUnreachable):
		s.Reason = transport.DialUnreachable
	}
	return s
}

var errInvalidPeer = errors.New("接続先の指定が不正です")
var errUnreachable = errors.New("相手に届きません")

// Probeは1回だけつなぎ、相手の証明書・鍵・版を確かめて閉じる。自分の鍵と役割は送らない。
func (t *Transport) Probe(ctx context.Context, p config.Peer) transport.DialStatus {
	peer, e := t.probe(ctx, p)
	if e == nil {
		return transport.DialStatus{State: transport.DialConnected, PeerID: peer}
	}
	s := classify(e)
	s.State = transport.DialStopped
	return s
}

func (t *Transport) probe(ctx context.Context, p config.Peer) (string, error) {
	_, mode, e := t.endpoint(p)
	if e != nil {
		return "", errInvalidPeer
	}
	if !t.reserve("") {
		return "", fmt.Errorf("connection_limit")
	}
	defer t.release("")
	c, channel, e := t.connect(ctx, p.URL, mode)
	if e != nil {
		return "", e
	}
	defer c.CloseNow()
	c.SetReadLimit(t.Config.Limits.FrameBytes)
	ctx, cancel := context.WithTimeout(ctx, config.HandshakeTimeout)
	defer cancel()
	challenge, e := t.verifyChallenge(ctx, c, p.PeerID, channel)
	return challenge.PeerID, e
}
