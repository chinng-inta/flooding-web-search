package webui

import (
	"context"
	"errors"
	"net"
	"net/http"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// Serveはctxが終わるまで画面を配る。
func Serve(ctx context.Context, l net.Listener, h http.Handler) error {
	s := &http.Server{
		Handler: h, ReadHeaderTimeout: config.HTTPHeaderTimeout, ReadTimeout: config.UIRequestTimeout, WriteTimeout: config.UIRequestTimeout,
		IdleTimeout: config.HTTPIdleTimeout, MaxHeaderBytes: 16 << 10, BaseContext: func(net.Listener) context.Context { return ctx },
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		<-ctx.Done()
		wait, cancel := context.WithTimeout(context.Background(), config.ShutdownTimeout)
		defer cancel()
		if s.Shutdown(wait) != nil {
			_ = s.Close()
		}
	}()
	if e := s.Serve(l); !errors.Is(e, http.ErrServerClosed) {
		return e
	}
	<-finished
	return nil
}

// Linkは、画面を開くリンクを作る。符号は、サーバーの記録に残らない#の後ろに付ける。
func (s *Server) Link(port string) string { return "http://127.0.0.1:" + port + "/#" + s.Issue() }
