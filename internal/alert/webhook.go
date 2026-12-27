// Package alert は、運用者が気付くべき状態をログと任意のWebhookへ知らせる。
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// Messageは通知先へPOSTするJSON。検索語・鍵・ファイルの内容は載せない。
type Message struct {
	Event    string    `json:"event"`
	Severity string    `json:"severity"`
	Text     string    `json:"text"`
	PeerID   string    `json:"peer_id"`
	Time     time.Time `json:"time"`
}

// Senderは通知を1件送る。
type Sender func(context.Context, Message) error

// WebhookはendpointへJSONをPOSTするSenderを返す。endpointが空ならnilを返し、何も送らない。
func Webhook(endpoint string) Sender {
	if endpoint == "" {
		return nil
	}
	client := &http.Client{Timeout: config.AlertTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, m Message) error {
		raw, e := json.Marshal(m)
		if e != nil {
			return e
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if e != nil {
			return errors.New("通知先のURLが不正です")
		}
		req.Header.Set("Content-Type", "application/json")
		res, e := client.Do(req)
		if e != nil {
			// url.ErrorはURLを含む。URLに秘密を含む通知先があるため、原因だけを返す。
			var u *url.Error
			if errors.As(e, &u) {
				e = u.Err
			}
			return e
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		if res.StatusCode/100 != 2 {
			return fmt.Errorf("通知先の応答 %d", res.StatusCode)
		}
		return nil
	}
}
