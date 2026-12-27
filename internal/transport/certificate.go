package transport

import "time"

// CertificateStatusは、公開ピアが自分で使うTLS証明書の状態。
type CertificateStatus struct {
	NotBefore time.Time `json:"not_before"`
	NotAfter  time.Time `json:"not_after"`
	// ReloadErrorは、最後に試した再読み込みの失敗理由。成功していれば空。
	ReloadError       string    `json:"reload_error,omitempty"`
	ReloadFailedSince time.Time `json:"reload_failed_since,omitzero"`
}
