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
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const shutdownTimeout = 14 * time.Second

type Options struct {
	Config          config.Hub
	Log             *slog.Logger
	Clock           clock.Clock
	Timers          clock.Timers
	UI              fs.FS
	AppJS           func() []byte
	Listening       func(net.Listener)
	ShutdownTimeout time.Duration
	background      *sync.WaitGroup
	migrations      fs.FS
}

type builder func(context.Context, *sqlitex.DB, Options) (http.Handler, error)

func Run(ctx context.Context, o Options) error { return run(ctx, o, wireHTTP) }

func run(ctx context.Context, o Options, build builder) error {
	if o.Clock == nil {
		o.Clock = clock.Real{}
	}
	if o.Timers == nil {
		o.Timers = clock.RealTimers()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var files syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &files); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", o.Config.Listen)
	if err != nil {
		return err
	}
	var app atomic.Pointer[http.Handler]
	starting := wrap(o, http.HandlerFunc(api.Unavailable), func() string { return "" })
	app.Store(&starting)
	server := httpx.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*app.Load()).ServeHTTP(w, r)
	}), o.Log)
	httpx.LimitConns(server, files.Cur, o.Config.TrustedProxies, o.Clock, o.Log)
	o.background = &sync.WaitGroup{}
	served := make(chan error, 1)
	go func() { served <- server.Serve(ln) }()
	o.Log.Info("listening", "address", ln.Addr().String())
	if o.Listening != nil {
		o.Listening(ln)
	}

	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: o.Config.DataDir, Readers: o.Config.DBReaders, ResetMetrics: o.Config.ResetMetrics, PreUpgrade: upgradeBackup(o), PreMetrics: metricsBackup(o), Migrations: o.migrations})
	if err == nil {
		var h http.Handler
		if h, err = build(ctx, db, o); err == nil {
			app.Store(&h)
			o.Log.Info("ready")
			select {
			case <-ctx.Done():
			case err = <-served:
				cancel()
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
	deadline, expire := context.WithTimeout(context.Background(), limit)
	defer expire()
	grace, expireGrace := context.WithTimeout(deadline, limit*4/5)
	defer expireGrace()
	if shutdownErr := server.Shutdown(grace); shutdownErr != nil {
		o.Log.Warn("closing connections that did not finish in time", "error", shutdownErr)
		server.Close()
	}
	if db == nil {
		return err
	}
	closed := make(chan error, 1)
	cancel()
	go func() {
		o.background.Wait()
		closed <- db.Close()
	}()
	select {
	case closeErr := <-closed:
		return errors.Join(err, closeErr)
	case <-deadline.Done():
		return errors.Join(err, errors.New("the databases did not close in time"))
	}
}

func wrap(o Options, h http.Handler, publicURL func() string) http.Handler {
	return httpx.Wrap(h, httpx.Options{
		Log:            o.Log,
		Clock:          o.Clock,
		TrustedProxies: o.Config.TrustedProxies,
		PublicURL:      publicURL,
	})
}
