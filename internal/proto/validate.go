package proto

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	MaxSamples   = 40
	MaxDisks     = 16
	MaxAddresses = 8
)

var ErrUnsupportedProtocol = errors.New("unsupported protocol version")

type ValidationError struct{ Field, Reason string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Reason }

func (r *PushRequest) Validate() error {
	if r.ProtocolVersion != version.ProtocolVersion {
		return ErrUnsupportedProtocol
	}
	err := cmp.Or(
		length("agent_version", r.AgentVersion, 1, math.MaxInt),
		require("sent_at", !r.SentAt.IsZero()),
		within("interval_seconds", r.IntervalSeconds, 10, 60),
		r.Host.validate(),
		within("stats.buffered_samples", r.Stats.BufferedSamples, 0, 20),
		within("stats.dropped_samples", r.Stats.DroppedSamples, 0, math.MaxInt),
		within("stats.consecutive_failures", r.Stats.ConsecutiveFailures, 0, math.MaxInt),
		require("samples", r.Samples != nil),
		within("samples", len(r.Samples), 0, MaxSamples),
	)
	if err != nil {
		return err
	}
	for i := range r.Samples {
		if err := r.Samples[i].validate(fmt.Sprintf("samples[%d].", i)); err != nil {
			return err
		}
	}
	return nil
}

func (r *EnrollRequest) Validate() error {
	if r.ProtocolVersion != version.ProtocolVersion {
		return ErrUnsupportedProtocol
	}
	return cmp.Or(
		length("agent_version", r.AgentVersion, 1, math.MaxInt),
		hostName(r.Name),
		optionalLength("group", r.Group, 60),
		optionalLength("provider", r.Provider, 60),
		optionalLength("region", r.Region, 60),
		r.Host.validate(),
	)
}

func (h *HostInfo) validate() error {
	err := cmp.Or(
		length("host.hostname", h.Hostname, 1, 253),
		optionalLength("host.os_name", h.OSName, 100),
		require("host.arch", slices.Contains([]string{"", "amd64", "arm64", "armv7", "other"}, h.Arch)),
		within("host.cores", h.Cores, 1, 4096),
		require("host.ram_total_bytes", h.RAMTotalBytes != nil),
		optional("host.ram_total_bytes", h.RAMTotalBytes, 0, math.MaxInt64),
		optional("host.disk_total_bytes", h.DiskTotalBytes, 0, math.MaxInt64),
		within("host.addresses", len(h.Addresses), 0, MaxAddresses),
	)
	if err != nil {
		return err
	}
	for i, a := range h.Addresses {
		if err := length(fmt.Sprintf("host.addresses[%d]", i), a, 0, 64); err != nil {
			return err
		}
	}
	return nil
}

func (s *Sample) validate(at string) error {
	availableMax := int64(math.MaxInt64)
	if s.MemTotalBytes != nil {
		availableMax = *s.MemTotalBytes
	}
	err := cmp.Or(
		require(at+"ts", !s.TS.IsZero()),
		optional(at+"interval_seconds", s.IntervalSeconds, 1, 3600),
		optional(at+"cpu_pct", s.CPUPct, 0, 100),
		optional(at+"load1", s.Load1, 0, math.MaxFloat64),
		optional(at+"load5", s.Load5, 0, math.MaxFloat64),
		optional(at+"load15", s.Load15, 0, math.MaxFloat64),
		optional(at+"mem_total_bytes", s.MemTotalBytes, 0, math.MaxInt64),
		optional(at+"mem_available_bytes", s.MemAvailableBytes, 0, availableMax),
		optional(at+"swap_total_bytes", s.SwapTotalBytes, 0, math.MaxInt64),
		optional(at+"swap_used_bytes", s.SwapUsedBytes, 0, math.MaxInt64),
		within(at+"disks", len(s.Disks), 0, MaxDisks),
		optional(at+"net_rx_bps", s.NetRxBps, 0, math.MaxFloat64),
		optional(at+"net_tx_bps", s.NetTxBps, 0, math.MaxFloat64),
		optional(at+"uptime_seconds", s.UptimeSeconds, 0, math.MaxInt64),
	)
	if err != nil {
		return err
	}
	for i, d := range s.Disks {
		disk := fmt.Sprintf("%sdisks[%d].", at, i)
		err := cmp.Or(
			length(disk+"mount", d.Mount, 1, 255),
			within(disk+"total_bytes", d.TotalBytes, 1, math.MaxInt64),
			require(disk+"used_bytes", d.UsedBytes != nil),
			optional(disk+"used_bytes", d.UsedBytes, 0, d.TotalBytes),
			optional(disk+"free_bytes", d.FreeBytes, 0, math.MaxInt64),
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func require(field string, ok bool) error {
	if ok {
		return nil
	}
	return &ValidationError{field, "missing or not allowed"}
}

func within[T cmp.Ordered](field string, v, lo, hi T) error {
	if v >= lo && v <= hi {
		return nil
	}
	return &ValidationError{field, fmt.Sprintf("%v is not between %v and %v", v, lo, hi)}
}

func optional[T cmp.Ordered](field string, v *T, lo, hi T) error {
	if v == nil {
		return nil
	}
	return within(field, *v, lo, hi)
}

func length(field, s string, lo, hi int) error {
	if n := utf8.RuneCountInString(s); n < lo || n > hi {
		return &ValidationError{field, fmt.Sprintf("length %d is not between %d and %d", n, lo, hi)}
	}
	return nil
}

func optionalLength(field string, s *string, hi int) error {
	if s == nil {
		return nil
	}
	return length(field, *s, 0, hi)
}

func hostName(s *string) error {
	if s == nil {
		return nil
	}
	return cmp.Or(
		length("name", *s, 1, 63),
		require("name", strings.Trim(*s, "abcdefghijklmnopqrstuvwxyz0123456789.-") == ""),
	)
}
