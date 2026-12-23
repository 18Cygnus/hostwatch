package hub

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireSetup(ctx context.Context, s *auth.Service, key secrets.Key, publicURL string, o Options) (map[string]http.Handler, error) {
	code, expires, err := s.StartSetup(ctx)
	switch {
	case errors.Is(err, auth.ErrSetupCompleted):
		if api.InsecurePublicURL(publicURL) {
			o.Log.Warn("public_url is plain HTTP on a public address; put the hub behind HTTPS", "public_url", publicURL)
		}
	case err != nil:
		return nil, err
	case code == "":
		o.Log.Info("setup is waiting for the code from hw bootstrap-token", "expires_at", expires.Format(time.RFC3339))
	default:
		printSetupCode(ctx, o.Log, code, expires)
	}
	return api.SetupHandlers(s, clock.Real{}, o.Log, key, o.Config.PublicURL), nil
}

func printSetupCode(ctx context.Context, log *slog.Logger, code string, expires time.Time) {
	record := slog.NewRecord(clock.Real{}.Now(), slog.LevelInfo, "setup code for the first admin", 0)
	record.Add("setup_code", code, "expires_at", expires.Format(time.RFC3339))
	if err := log.Handler().Handle(ctx, record); err != nil {
		log.Error("the setup code was not written to the log", "error", err)
	}
}

func currentPublicURL(ctx context.Context, db sqlitex.File, log *slog.Logger) func() string {
	type read struct {
		commits uint64
		url     string
	}
	var last atomic.Pointer[read]
	last.Store(&read{commits: ^uint64(0)})
	ctx = context.WithoutCancel(ctx)
	return func() string {
		seen, commits := last.Load(), db.Writer.Commits()
		if seen.commits == commits {
			return seen.url
		}
		url, err := storeconfig.PublicURL(ctx, db.Reader)
		if err != nil {
			log.Warn("public_url could not be read", "error", err)
			return seen.url
		}
		last.Store(&read{commits, url})
		return url
	}
}
