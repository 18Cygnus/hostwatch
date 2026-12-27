package hub

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/18cygnus/hostwatch/internal/check"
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
		Dial: guard.Dial, Lookup: guard.Lookup, Routed: netguard.Routed, Home: netguard.Home, Publish: publish, Returned: returned, Log: o.Log})
	if err == nil {
		o.background.Go(func() { u.Run(ctx) })
	}
	return u, err
}

// unanswered tells silence from an answer that was not the right one, such as an error page.
func unanswered(failure string) bool {
	code, _, _ := strings.Cut(failure, " ")
	switch code {
	case string(netguard.Timeout), string(netguard.DNSFailed), string(netguard.ConnectFailed),
		string(check.DNS), string(check.Unreachable):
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
		var broken int64
		var failure string
		var states map[string]storemetrics.CheckState
		var reported map[string]int64
		if err := db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			if called, broken, failure, err = storemetrics.HeartbeatAnswered(ctx, tx); err != nil {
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
		add := func(target string, primary bool, answered, failed int64, failure string) {
			if failure != "" && !unanswered(failure) {
				answered, failed = max(answered, failed), 0
			}
			w := uplink.Witness{Host: netguard.HostOf(target), Primary: primary, Answered: answered, Failed: failed}
			if u, err := url.Parse(target); err == nil && u.Host != "" {
				w.Port = u.Port()
				if w.Port == "" {
					w.Port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
				}
			} else if _, port, err := net.SplitHostPort(target); err == nil {
				w.Port = port
			} else {
				w.Ping = true
			}
			out = append(out, w)
		}
		if opened, err := key.Open(secrets.HeartbeatURL(), heartbeat); err == nil && called > 0 {
			add(string(opened), true, called, broken, failure)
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
			failed := c.LastErrorAt
			if c.LastError == "" {
				failed = 0
			}
			add(to, true, c.LastSuccessAt, failed, c.LastError)
		}
		for _, c := range checks {
			if s := states[c.ID]; c.PausedAt == nil && s.LastOKAt != nil {
				answered, failed := *s.LastOKAt, int64(0)
				if s.Failures > 0 && s.LastFailAt != nil {
					failed = *s.LastFailAt
				}
				add(c.Target, false, answered, failed, s.LastError)
			}
		}
		for address, at := range reported {
			out = append(out, uplink.Witness{Host: address, Answered: at})
		}
		return out, nil
	}
}
