package ingest

import (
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
	maxAhead       = 600 * time.Second
	shiftThreshold = 300_000
	shiftReuse     = 30_000
)

var (
	ErrUnknownHost      = errors.New("unknown host")
	ErrInvalidTimestamp = errors.New("a sample is more than 600 seconds ahead of the hub clock or of sent_at")
)

func (s *Service) Push(ctx context.Context, hostID, remoteIP string, received time.Time, r *proto.PushRequest) (proto.PushResponse, error) {
	var settings storeconfig.AgentSettings
	var facts storeconfig.Facts
	var paused bool
	err := s.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if settings, err = storeconfig.ReadAgentSettings(ctx, tx); err != nil {
			return err
		}
		facts, paused, err = storeconfig.HostFacts(ctx, tx, hostID)
		return err
	})
	if errors.Is(err, storeconfig.ErrNotFound) {
		s.forget(hostID)
		err = ErrUnknownHost
	}
	if err != nil {
		return proto.PushResponse{}, err
	}

	skew := r.SentAt.Sub(received).Milliseconds()
	future := slices.ContainsFunc(r.Samples, func(sample proto.Sample) bool {
		return sample.TS.Sub(received) > maxAhead || sample.TS.Sub(r.SentAt) > maxAhead
	})
	oldest := received.Add(-time.Duration(settings.RetentionSamplesHours) * time.Hour).Unix()
	response := proto.PushResponse{
		ServerTime:  received.UTC().Truncate(time.Second),
		HostID:      hostID,
		Paused:      paused,
		ClockSkewMS: skew,
		Hints:       s.hints(settings),
	}
	gone := false
	write := context.WithoutCancel(ctx)
	done, err := s.queue.Add(len(r.Samples), func(tx *sqlitex.Tx) error {
		if gone = !s.alive(hostID); gone {
			return nil
		}
		if err := storemetrics.Touch(write, tx, hostID, received.Unix()); err != nil {
			return err
		}
		if future {
			return storemetrics.SetSkew(write, tx, hostID, skew)
		}
		last, err := storemetrics.ClockShift(write, tx, hostID)
		if err != nil {
			return err
		}
		push := storemetrics.Push{HostID: hostID, RemoteIP: remoteIP, AgentVersion: r.AgentVersion, Received: received.Unix(),
			SkewMS: skew, ShiftMS: nextShift(last, skew), IntervalSeconds: r.IntervalSeconds}
		var shift time.Duration
		if push.ShiftMS != nil {
			response.TSReplaced = true
			shift = (time.Duration(*push.ShiftMS) * time.Millisecond).Round(time.Second)
		}
		for i := range r.Samples {
			sample := &r.Samples[i]
			ts := sample.TS.Add(-shift).Unix()
			if ts < oldest {
				response.TooOld++
				continue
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
			if ts >= push.LastSampleTS {
				push.LastSampleTS, push.Uptime = ts, sample.UptimeSeconds
			}
			if err := storemetrics.InsertDisks(write, tx, hostID, ts, sample.Disks); err != nil {
				return err
			}
		}
		return storemetrics.SetPresence(write, tx, push)
	})
	if errors.Is(err, storemetrics.ErrQueueFull) {
		s.Touch(ctx, hostID, received)
	}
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
	if s.Alerts != nil {
		s.Alerts.Poke(hostID)
	}
	return response, nil
}

func nextShift(last *int64, skew int64) *int64 {
	switch {
	case last != nil && abs(skew-*last) <= shiftReuse:
		return last
	case abs(skew) > shiftThreshold:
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
		return storemetrics.Touch(ctx, tx, hostID, received.Unix())
	})
	return done
}
