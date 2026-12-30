package mcpserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

const (
	// Pathは、HTTPのMCPを待ち受けるパス。
	Path           = "/mcp"
	minTokenLength = 32
	maxRequestBody = 64 << 10
	// 検索の期限の上限に、読み書きの余裕を足した時間。
	writeTimeout = 30 * time.Second
)

// LoadTokenは合言葉を読む。ファイルがなければ作る。
// クライアントに設定する値なので、管理用の合言葉と違い、起動のたびに変えない。
func LoadToken(path string) (string, error) {
	body, e := os.ReadFile(path)
	if errors.Is(e, fs.ErrNotExist) {
		return createToken(path)
	}
	if e != nil {
		return "", fmt.Errorf("MCPの合言葉を読めません: %w", e)
	}
	token := strings.TrimSpace(string(body))
	if len(token) < minTokenLength || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("%qの合言葉が不正です。空白を含まない%d文字以上の英数字にするか、ファイルを消して作り直してください", path, minTokenLength)
	}
	return token, nil
}

func createToken(path string) (string, error) {
	raw := make([]byte, 32)
	if _, e := rand.Read(raw); e != nil {
		return "", e
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return "", fmt.Errorf("MCPの合言葉を保存できません: %w", e)
	}
	// 既にあるファイルは上書きしない。
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return "", fmt.Errorf("MCPの合言葉を保存できません: %w", e)
	}
	_, e = f.WriteString(token + "\n")
	if e = errors.Join(e, f.Close()); e != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("MCPの合言葉を保存できません: %w", e)
	}
	return token, nil
}

// Handlerは、合言葉を持つ要求だけをMCPサーバーに渡す。
func Handler(s *mcp.Server, token string) http.Handler {
	// 会話の状態を持たないので、fwsdを再起動しても、つないでいるクライアントはそのまま使える。
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: maxRequestBody, PropagateRequestCancellation: true,
		// ループバックで受けて外側のプロキシが公開する構成では、Hostが公開名になる。
		// DNSリバインディングで届いたブラウザーの要求は、合言葉がないので拒否される。
		DisableLocalhostProtection: true,
	})
	protected := http.NewCrossOriginProtection().Handler(h)
	mux := http.NewServeMux()
	mux.HandleFunc(Path, func(w http.ResponseWriter, r *http.Request) {
		scheme, got, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "合言葉が必要です", http.StatusUnauthorized)
			return
		}
		protected.ServeHTTP(w, r)
	})
	return mux
}

// Serveはctxが終わるまで待ち受け、応答中の要求を書き終えてから戻る。
func Serve(ctx context.Context, l net.Listener, h http.Handler) error {
	s := &http.Server{Handler: h, ReadHeaderTimeout: config.HTTPHeaderTimeout, ReadTimeout: writeTimeout, WriteTimeout: writeTimeout, IdleTimeout: config.HTTPIdleTimeout, MaxHeaderBytes: 16 << 10}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		<-ctx.Done()
		ctx, cancel := context.WithTimeout(context.Background(), config.ShutdownTimeout)
		defer cancel()
		_ = s.Shutdown(ctx)
	}()
	if e := s.Serve(l); !errors.Is(e, http.ErrServerClosed) {
		return e
	}
	<-finished
	return nil
}
