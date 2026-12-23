package httpx

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"syscall"
	"time"
)

const (
	maxHeaderBytes = 16<<10 - 4096
	tcpUserTimeout = 0x12
	lostPeerMS     = 30_000
)

func NewServer(h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		ConnContext:       dropLostPeers,
	}
}

func dropLostPeers(ctx context.Context, c net.Conn) context.Context {
	if conn, ok := c.(syscall.Conn); ok {
		if raw, err := conn.SyscallConn(); err == nil {
			raw.Control(func(fd uintptr) { syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout, lostPeerMS) })
		}
	}
	return ctx
}

func NoWriteDeadline(w http.ResponseWriter) {
	http.NewResponseController(w).SetWriteDeadline(time.Time{})
}

func IgnoreBody(w http.ResponseWriter) {
	http.NewResponseController(w).SetReadDeadline(time.Unix(1, 0))
}

func Stream(closing context.Context, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(closing, cancel)()
		NoWriteDeadline(w)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
