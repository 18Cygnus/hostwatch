package hub

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const shutdownTimeout = 15 * time.Second

type Options struct {
	Config          config.Hub
	Log             *slog.Logger
	UI              fs.FS
	AppJS           func() []byte
	Listening       func(net.Addr)
	ShutdownTimeout time.Duration
}

type builder func(context.Context, *sqlitex.DB, Options) (http.Handler, error)

func Run(ctx context.Context, o Options) error { return run(ctx, o, wireHTTP) }

func run(ctx context.Context, o Options, build builder) error {
	ln, err := net.Listen("tcp", o.Config.Listen)
	if err != nil {
		return err
	}
	var app atomic.Pointer[http.Handler]
	starting := wrap(o, http.HandlerFunc(api.Unavailable), "")
	app.Store(&starting)
	var inflight sync.RWMutex
	server := httpx.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inflight.RLock()
		defer inflight.RUnlock()
		(*app.Load()).ServeHTTP(w, r)
	}), httpx.DefaultLimits, o.Log)
	served := make(chan error, 1)
	go func() { served <- server.Serve(ln) }()
	o.Log.Info("listening", "address", ln.Addr().String())
	if o.Listening != nil {
		o.Listening(ln.Addr())
	}

	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: o.Config.DataDir, Readers: o.Config.DBReaders, ResetMetrics: o.Config.ResetMetrics})
	if err == nil {
		var h http.Handler
		if h, err = build(ctx, db, o); err == nil {
			app.Store(&h)
			o.Log.Info("ready")
			select {
			case <-ctx.Done():
			case err = <-served:
			}
		}
	}
	if errors.Is(err, context.Canceled) {
		err = nil
	}

	limit := o.ShutdownTimeout
	if limit == 0 {
		limit = shutdownTimeout
	}
	deadline, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	stop(deadline, limit, server, &inflight, o.Log)
	if db == nil {
		return err
	}
	closed := make(chan error, 1)
	go func() { closed <- db.Close() }()
	select {
	case closeErr := <-closed:
		return errors.Join(err, closeErr)
	case <-deadline.Done():
		return errors.Join(err, errors.New("the databases did not close in time"))
	}
}

func stop(deadline context.Context, limit time.Duration, server *http.Server, inflight *sync.RWMutex, log *slog.Logger) {
	grace, cancel := context.WithTimeout(deadline, limit*4/5)
	defer cancel()
	if err := server.Shutdown(grace); err != nil {
		log.Warn("closing connections that did not finish in time", "error", err)
		server.Close()
	}
	idle := make(chan struct{})
	go func() {
		inflight.Lock()
		close(idle)
	}()
	settle, cancelSettle := context.WithTimeout(deadline, limit/10)
	defer cancelSettle()
	select {
	case <-idle:
	case <-settle.Done():
	}
}

func wrap(o Options, h http.Handler, publicURL string) http.Handler {
	return httpx.Wrap(h, httpx.Options{
		Log:            o.Log,
		Clock:          clock.Real{},
		TrustedProxies: o.Config.TrustedProxies,
		PublicURL:      func() string { return publicURL },
	})
}
