package check

import (
	"cmp"
	"context"
	"errors"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	unknown    = "unknown"
	ok         = "ok"
	warn       = "warn"
	crit       = "crit"
	slowCycles = 3
)

var errStale = errors.New("check: the check changed while it was probed")

type Updated struct {
	CheckID    string                    `json:"check_id"`
	Status     readmodel.Status          `json:"status"`
	LastResult *storemetrics.CheckResult `json:"last_result"`
}

func StatusOf(paused bool, state string) readmodel.Status {
	switch {
	case paused:
		return readmodel.StatusPaused
	case state == "" || state == unknown:
		return readmodel.StatusPending
	}
	return readmodel.Status(state)
}

func rowOf(r Result, at time.Time, manual bool) storemetrics.CheckResult {
	row := storemetrics.CheckResult{TS: at.UTC().Truncate(time.Second), Probe: "hub", OK: r.OK, Slow: r.Slow,
		LatencyMS: r.LatencyMS, TLSDaysLeft: r.TLSDaysLeft, Trigger: "scheduled"}
	if manual {
		row.Trigger = "manual"
	}
	if r.StatusCode != 0 {
		row.StatusCode = &r.StatusCode
	}
	if r.Error != "" {
		code := string(r.Error)
		row.Error = &code
	}
	return row
}

func (s *Scheduler) record(ctx context.Context, job storeconfig.Check, r Result, manual bool) (row storemetrics.CheckResult, err error) {
	row = rowOf(r, s.Clock.Now(), manual)
	var current storeconfig.Check
	var state storemetrics.CheckState
	var last []storemetrics.CheckResult
	err = s.DB.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if current, err = storeconfig.CheckByID(ctx, s.DB.Hostwatch.Reader, job.ID); err != nil {
			return err
		}
		if current.PausedAt != nil || SpecOf(current) != SpecOf(job) {
			return errStale
		}
		now := s.Clock.Now()
		states, err := storemetrics.CheckStates(ctx, tx, job.ID)
		if err != nil {
			return err
		}
		state = states[job.ID]
		before := cmp.Or(state.State, unknown)
		state.CheckID, state.State, state.Since = job.ID, before, cmp.Or(state.Since, now.Unix())
		row.TS, row.InMaintenance = now.UTC().Truncate(time.Second), s.InMaintenance(current, now)
		switch r.Error {
		case ICMPNotPermitted:
			state.LastError = string(ICMPNotPermitted)
			if !manual {
				state.State, state.Failures, state.Successes = unknown, 0, 0
			}
		case HubOffline:
			state.LastError = string(HubOffline)
		default:
			if err := observe(ctx, tx, &state, row, r.TLSNotAfter, manual); err != nil {
				return err
			}
		}
		if state.State != before {
			state.Since = now.Unix()
		}
		if err := storemetrics.SaveCheckState(ctx, tx, state); err != nil {
			return err
		}
		if last, err = storemetrics.Results(ctx, tx, job.ID, storemetrics.ResultFilter{Before: now.Unix() + 1, Limit: 1}); err != nil {
			return err
		}
		level, text := change(before, state, *cmp.Or(row.StatusCode, new(int)), current.Name)
		if level == "" {
			return nil
		}
		return storemetrics.CheckEvent(ctx, tx, level, current.HostID, current.ID, text, now.Unix())
	})
	if err != nil {
		return row, err
	}
	update := Updated{CheckID: job.ID, Status: StatusOf(false, state.State)}
	if len(last) > 0 {
		update.LastResult = &last[0]
	}
	s.Publish("check.updated", update)
	if s.Judge != nil {
		s.Judge.Checked(current.HostID)
	}
	return row, nil
}

func observe(ctx context.Context, tx *sqlitex.Tx, state *storemetrics.CheckState, row storemetrics.CheckResult, notAfter *int64, manual bool) error {
	if err := storemetrics.SaveCheckResult(ctx, tx, state.CheckID, row); err != nil {
		return err
	}
	at := row.TS.Unix()
	state.LastResultAt, state.LastLatencyMS = &at, row.LatencyMS
	if row.TLSDaysLeft != nil {
		state.TLSDaysLeft, state.TLSNotAfter = row.TLSDaysLeft, notAfter
	}
	if row.OK {
		state.LastOKAt = &at
	} else {
		state.LastFailAt = &at
	}
	if manual {
		if state.LastError == string(ICMPNotPermitted) || state.LastError == string(HubOffline) {
			state.LastError = ""
		}
		return nil
	}
	if !row.OK {
		state.State, state.LastError = crit, *row.Error
		state.Failures, state.Successes = state.Failures+1, 0
		return nil
	}
	state.State, state.LastError = ok, ""
	state.Failures, state.Successes = 0, state.Successes+1
	if state.Successes < slowCycles {
		return nil
	}
	slow, err := storemetrics.LastCyclesSlow(ctx, tx, state.CheckID, slowCycles, at)
	if slow {
		state.State = warn
	}
	return err
}

func change(before string, after storemetrics.CheckState, status int, name string) (level, text string) {
	switch {
	case after.State == before:
	case after.State == crit:
		return crit, name + " is failing: " + readmodel.Reason(after.LastError, status)
	case after.State == warn:
		return warn, name + " is slow"
	case after.State == ok && before != unknown:
		return ok, name + " recovered"
	}
	return "", ""
}
