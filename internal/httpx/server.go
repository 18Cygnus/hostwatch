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
)

var StreamLostAfter = 60 * time.Second

type connKey struct{}

func NewServer(h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		ConnContext:       func(ctx context.Context, c net.Conn) context.Context { return context.WithValue(ctx, connKey{}, c) },
	}
}

func setUserTimeout(conn syscall.Conn, after time.Duration) {
	if raw, err := conn.SyscallConn(); err == nil {
		raw.Control(func(fd uintptr) {
			syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout, int(after.Milliseconds()))
		})
	}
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
		if conn, ok := r.Context().Value(connKey{}).(syscall.Conn); ok {
			setUserTimeout(conn, StreamLostAfter)
			defer setUserTimeout(conn, 0)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
