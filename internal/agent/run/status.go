package run

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/clock"
)

const (
	statusPoll = 500 * time.Millisecond
	staleAfter = 3 * maxInterval
)

var statusCodes = map[client.Phase]int{
	client.Online: 0, client.Retrying: 1, client.PhaseUnauthorized: 2, client.PhaseIncompatible: 3,
}

func Status(ctx context.Context, o Options, wait time.Duration) (int, error) {
	elapsed := clock.Stopwatch()
	for {
		cred, err := creds.Read(o.CredsFile)
		enrolled := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return ExitConfig, &Error{ExitConfig, err}
		}
		state, err := creds.ReadState(creds.StatePath(o.CredsFile))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return ExitConfig, &Error{ExitConfig, err}
		}
		state.State = cmp.Or(state.State, string(client.Retrying))
		if state.State == string(client.Online) && o.Clock.Now().Sub(state.LastOKAt).Abs() > staleAfter {
			state.State, state.Since = string(client.Retrying), time.Time{}
		}
		code, known := statusCodes[client.Phase(state.State)]
		if !known {
			return ExitConfig, fail(ExitConfig, "unknown state in %s", creds.StatePath(o.CredsFile))
		}
		if !enrolled {
			code = ExitNotEnrolled
		}
		if code != 0 && elapsed() < wait && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-clock.After(statusPoll):
			}
			continue
		}
		if !enrolled {
			fmt.Fprintln(o.Out, "state: not enrolled")
			return code, nil
		}
		at := func(t time.Time) string {
			if t.IsZero() {
				return "never"
			}
			return t.UTC().Format(time.RFC3339)
		}
		since := ""
		if !state.Since.IsZero() {
			since = " since " + at(state.Since)
		}
		fmt.Fprintf(o.Out, "state: %s%s\nhub: %s\nhost_id: %s\nname: %q\nsecret: %.8s…\nlast success: %s\n"+
			"buffered samples: %d\ndropped samples: %d\nclock skew: %d ms\n",
			state.State, since, cred.HubURL, cred.HostID, cred.Name, cred.AgentSecret, at(state.LastOKAt),
			state.Buffered, state.Dropped, state.ClockSkewMS)
		return code, nil
	}
}
