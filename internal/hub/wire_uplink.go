package hub

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/uplink"
)

func wireUplink(ctx context.Context, db *sqlitex.DB, key secrets.Key, guard *netguard.Guard, publish func(string, any), returned func(), o Options) (*uplink.Uplink, error) {
	u, err := uplink.New(ctx, uplink.Options{DB: db, Clock: o.Clock, Timers: o.Timers, Witnesses: witnesses(db, key),
		Dial: guard.Dial, Lookup: guard.Lookup, Routed: netguard.Routed, Publish: publish, Returned: returned, Log: o.Log})
	if err == nil {
		o.background.Go(func() { u.Run(ctx) })
	}
	return u, err
}

func unanswered(failure string) bool {
	code, _, _ := strings.Cut(failure, " ")
	switch netguard.Code(code) {
	case netguard.Timeout, netguard.DNSFailed, netguard.ConnectFailed:
		return true
	}
	return false
}

func witnesses(db *sqlitex.DB, key secrets.Key) func(context.Context) ([]uplink.Witness, error) {
	return func(ctx context.Context) (out []uplink.Witness, err error) {
		var heartbeat []byte
		var channels []storeconfig.Channel
		var checks []storeconfig.Check
		if err := db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			if heartbeat, _, err = storeconfig.HeartbeatURL(ctx, tx); err != nil {
				return err
			}
			if channels, err = storeconfig.Channels(ctx, tx, ""); err != nil {
				return err
			}
			checks, err = storeconfig.Checks(ctx, tx, "")
			return err
		}); err != nil {
			return nil, err
		}
		var called int64
		var failure string
		var states map[string]storemetrics.CheckState
		var reported map[string]int64
		if err := db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			if called, failure, err = storemetrics.HeartbeatAnswered(ctx, tx); err != nil {
				return err
			}
			if states, err = storemetrics.CheckStates(ctx, tx, ""); err != nil {
				return err
			}
			reported, err = storemetrics.ReportedFrom(ctx, tx)
			return err
		}); err != nil {
			return nil, err
		}
		add := func(target string, primary, failing bool, answered int64) {
			w := uplink.Witness{Host: netguard.HostOf(target), Primary: primary, Failing: failing, Answered: answered}
			if u, err := url.Parse(target); err == nil && u.Host != "" {
				w.Port = u.Port()
				if w.Port == "" {
					w.Port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
				}
			} else if _, port, err := net.SplitHostPort(target); err == nil {
				w.Port = port
			}
			out = append(out, w)
		}
		if opened, err := key.Open(secrets.HeartbeatURL(), heartbeat); err == nil && called > 0 {
			add(string(opened), true, unanswered(failure), called)
		}
		for _, c := range channels {
			config, readable := notify.Open(key, c.ID, c.Type, c.ConfigEnc)
			if !c.Enabled || !readable || (c.LastSuccessAt == 0 || c.LastSuccessAt < c.UpdatedAt) && (c.LastTestOK == nil || !*c.LastTestOK) {
				continue
			}
			_, to := config.Destination()
			if c.Type == "telegram" {
				to = "https://api.telegram.org"
			}
			add(to, true, unanswered(c.LastError), c.LastSuccessAt)
		}
		for _, c := range checks {
			if s := states[c.ID]; c.PausedAt == nil && s.LastOKAt != nil {
				add(c.Target, false, s.Failures > 0, *s.LastOKAt)
			}
		}
		for address, at := range reported {
			out = append(out, uplink.Witness{Host: address, Answered: at})
		}
		return out, nil
	}
}
