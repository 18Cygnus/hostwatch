package ingest

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	maxAhead   = 600 * time.Second
	judgedAge  = 10 * time.Minute
	shiftReuse = 30_000
)

var (
	ErrUnknownHost      = errors.New("unknown host")
	ErrInvalidTimestamp = errors.New("a sample is more than 600 seconds ahead of the hub clock or of sent_at")
)

func (s *Service) Push(ctx context.Context, hostID, remoteIP string, received time.Time, r *proto.PushRequest) (proto.PushResponse, error) {
	var settings storeconfig.AgentSettings
	var facts storeconfig.Facts
	var paused bool
	read := func(tx *sqlitex.Tx) (err error) {
		if settings, err = storeconfig.ReadAgentSettings(ctx, tx); err != nil {
			return err
		}
		facts, paused, err = storeconfig.HostFacts(ctx, tx, hostID)
		return err
	}
	err := s.db.Hostwatch.Reader.Do(ctx, read)
	if errors.Is(err, storeconfig.ErrNotFound) {
		err = s.db.Hostwatch.Writer.Do(ctx, read)
	}
	if errors.Is(err, storeconfig.ErrNotFound) {
		s.Revoke(hostID)
		err = ErrUnknownHost
	}
	if err != nil {
		return proto.PushResponse{}, err
	}

	skew := r.SentAt.Sub(received).Milliseconds()
	future := ahead(received, r)
	oldest := received.Add(-cmp.Or(s.retention, time.Duration(settings.RetentionSamplesHours)*time.Hour)).Unix()
	response := proto.PushResponse{
		ServerTime:  received.UTC().Truncate(time.Second),
		HostID:      hostID,
		Paused:      paused,
		ClockSkewMS: skew,
		Hints:       s.hints(settings),
	}
	rolledSince := received.Add(-time.Duration(settings.RetentionRollup1mDays) * 24 * time.Hour).Unix()
	gone := false
	var newest *proto.Sample
	write := context.WithoutCancel(ctx)
	done, err := s.queue.Add(len(r.Samples), func(tx *sqlitex.Tx) error {
		if gone = !s.alive(hostID); gone {
			return nil
		}
		last, err := storemetrics.Touch(write, tx, hostID, received.Unix(), s.clock.Now().Unix())
		if err != nil {
			return err
		}
		if future {
			return storemetrics.SetSkew(write, tx, hostID, skew)
		}
		push := storemetrics.Push{HostID: hostID, RemoteIP: remoteIP, AgentVersion: r.AgentVersion, Received: received.Unix(),
			SkewMS: skew, ShiftMS: nextShift(last, skew), IntervalSeconds: r.IntervalSeconds}
		var shift time.Duration
		if push.ShiftMS != nil {
			response.TSReplaced = true
			shift = (time.Duration(*push.ShiftMS) * time.Millisecond).Round(time.Second)
		}
		var stored []int64
		for i := range r.Samples {
			sample := &r.Samples[i]
			ts := sample.TS.Add(-shift).Unix()
			if ts < oldest {
				response.TooOld++
				continue
			}
			if newest == nil || ts > newest.TS.Unix() {
				latest := *sample
				latest.TS = time.Unix(ts, 0).UTC()
				newest = &latest
			}
			inserted, err := storemetrics.InsertSample(write, tx, hostID, ts, sample)
			if err != nil {
				return err
			}
			if !inserted {
				response.Duplicate++
				continue
			}
			response.Accepted++
			stored = append(stored, ts)
			if ts >= push.LastSampleTS {
				push.LastSampleTS, push.Uptime = ts, sample.UptimeSeconds
			}
			if err := storemetrics.InsertDisks(write, tx, hostID, ts, sample.Disks); err != nil {
				return err
			}
		}
		if err := storemetrics.RollLate(write, tx, hostID, stored, oldest, rolledSince); err != nil {
			return err
		}
		return storemetrics.SetPresence(write, tx, push)
	})
	if err == nil {
		err = <-done
	}
	switch {
	case err != nil:
		return response, err
	case gone:
		return response, ErrUnknownHost
	case future:
		return response, ErrInvalidTimestamp
	}
	if err := s.setFacts(ctx, hostID, facts, hostFacts(r.AgentVersion, &r.Host)); err != nil {
		s.log.Error("host facts not updated", "host_id", hostID, "error", err)
	}
	if newest != nil && received.Sub(newest.TS) > judgedAge {
		newest = nil
	}
	s.Poke(hostID, newest)
	return response, nil
}

func (s *Service) Poke(hostID string, newest *proto.Sample) {
	if s.Alerts != nil {
		s.Alerts.Poke(hostID, newest)
	}
}

func ahead(received time.Time, r *proto.PushRequest) bool {
	return slices.ContainsFunc(r.Samples, func(sample proto.Sample) bool {
		return sample.TS.Sub(received) > maxAhead || sample.TS.Sub(r.SentAt) > maxAhead
	})
}

func nextShift(last *int64, skew int64) *int64 {
	switch {
	case last != nil && abs(skew-*last) <= shiftReuse:
		return last
	case abs(skew) > proto.SkewLimitMS:
		return &skew
	}
	return nil
}

func abs(v int64) int64 { return max(v, -v) }

func (s *Service) Touch(ctx context.Context, hostID string, received time.Time) <-chan error {
	ctx = context.WithoutCancel(ctx)
	done, _ := s.queue.Add(0, func(tx *sqlitex.Tx) error {
		if !s.alive(hostID) {
			return nil
		}
		_, err := storemetrics.Touch(ctx, tx, hostID, received.Unix(), s.clock.Now().Unix())
		return err
	}, func(err error) {
		if n := s.unrecorded.Add(s.clock.Now(), 1); n > 0 {
			s.log.Error("presence not recorded", "failures", n, "host_id", hostID, "error", err)
		}
	})
	return done
}
