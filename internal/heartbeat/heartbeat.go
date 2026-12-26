package heartbeat

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	every   = time.Minute
	timeout = 10 * time.Second
)

type Client interface {
	Do(*http.Request, netguard.Options) (*http.Response, error)
}

func Call(ctx context.Context, client Client, url string) (status int, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, &netguard.Error{Code: netguard.BlockedTarget}
	}
	req.Header.Set("User-Agent", "hostwatch/"+version.Version)
	resp, err := client.Do(req, netguard.Options{})
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, netguard.StatusError(resp.StatusCode)
}

type Sender struct {
	DB      *sqlitex.DB
	Key     secrets.Key
	Client  Client
	Health  func(context.Context) (code string, err error)
	Publish func(string, any)
	Clock   clock.Clock
	Log     *slog.Logger

	trouble string
	held    atomic.Value
}

func (s *Sender) Held() string {
	code, _ := s.held.Load().(string)
	return code
}

func (s *Sender) hold(code string) {
	if before, _ := s.held.Swap(code).(string); before != code {
		s.Publish("hub.status_changed", struct{}{})
	}
}

func (s *Sender) Run(ctx context.Context, timers clock.Timers) {
	next := timers.After(every)
	for {
		select {
		case <-ctx.Done():
			return
		case <-next:
		}
		next = timers.After(every)
		s.Beat(ctx)
	}
}

func (s *Sender) stored(ctx context.Context) (sealed []byte, err error) {
	err = s.DB.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		var reentry bool
		if sealed, reentry, err = storeconfig.HeartbeatURL(ctx, tx); reentry {
			sealed = nil
		}
		return err
	})
	return sealed, err
}

func (s *Sender) Beat(ctx context.Context) {
	sealed, err := s.stored(ctx)
	if err != nil {
		s.report(ctx, "heartbeat URL not read", err.Error())
		return
	}
	url, err := s.Key.Open(secrets.HeartbeatURL(), sealed)
	if err != nil {
		s.hold("")
		return
	}
	code, sick := s.Health(ctx)
	s.hold(code)
	if sick != nil {
		s.report(ctx, "heartbeat not sent, the hub is not healthy", sick.Error())
		return
	}
	_, failure := Call(ctx, s.Client, string(url))
	reason := ""
	if failure != nil {
		reason = failure.Error()
		s.report(ctx, "heartbeat call failed", reason)
	} else if s.trouble != "" {
		s.trouble = ""
		s.Log.Info("heartbeat works again")
	}
	if err := s.record(ctx, sealed, reason); err != nil {
		s.report(ctx, "heartbeat result not stored", err.Error())
	}
}

func (s *Sender) report(ctx context.Context, what, why string) {
	if trouble := what + why; trouble != s.trouble && ctx.Err() == nil {
		s.trouble = trouble
		s.Log.Warn(what, "reason", why)
	}
}

func (s *Sender) record(ctx context.Context, sealed []byte, failure string) error {
	err := s.DB.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		current, err := s.stored(ctx)
		if err != nil || !bytes.Equal(current, sealed) {
			return err
		}
		return storemetrics.HeartbeatCalled(ctx, tx, failure, s.Clock.Now().Unix())
	})
	if err == nil {
		s.Publish("hub.status_changed", struct{}{})
	}
	return err
}
