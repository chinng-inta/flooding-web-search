package transport

import "time"

// DialStateは、自分からつなぐ1つの接続先の状態。
type DialState string

const (
	DialConnecting DialState = "connecting"
	DialConnected  DialState = "connected"
	// DialRetryingは失敗したか切れた後で、次の試みを待っている状態。
	DialRetrying DialState = "retrying"
	// DialStoppedは設定の誤りなどで、もう試さない状態。
	DialStopped DialState = "stopped"
)

// つながらない理由。画面はこの名前だけを見て説明を選ぶ。
const (
	DialUnreachable  = "unreachable"
	DialCertificate  = "certificate"
	DialPeerID       = "peer_id_mismatch"
	DialVersion      = "protocol_version"
	DialAuthMode     = "auth_mode"
	DialIdentity     = "authentication"
	DialRefused      = "refused"
	DialDisconnected = "disconnected"
	DialInvalid      = "invalid_peer"
	DialDuplicate    = "duplicate_connection"
)

// DialStatusは接続の状態。相手が送った文字列は、版のほかには載せない。
type DialStatus struct {
	State  DialState
	Reason string
	// Detailは、相手に断られたときの理由の名前。知らない理由なら空。
	Detail string
	// RemoteVersionは、版が違うときに相手が示した版。
	RemoteVersion string
	PeerID        string
	Retry         time.Time
}
