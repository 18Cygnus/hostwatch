package hub

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (w *world) livingDomains(t *target, at time.Duration) (n int) {
	seen := map[string]bool{}
	for _, o := range slices.Concat(w.targets, w.primary) {
		_, err := netip.ParseAddr(o.key)
		if o.host || err == nil || strings.HasSuffix(o.key, ".lan") || seen[domainOf(o.key)] || o.died > 0 && o.died < at || !strings.Contains(o.key, ".") {
			continue
		}
		if slices.ContainsFunc(w.dns, func(b blackout) bool {
			return b.domain != "" && strings.HasSuffix(o.key, b.domain) && b.from < at && b.to > at-20*time.Minute
		}) {
			continue
		}
		seen[domainOf(o.key)] = true
	}
	return len(seen)
}

func (w *world) strict(o outcomeOf) (wrong []string) {
	if len(w.dns) == 0 {
		return nil
	}
	say := func(f string, a ...any) { wrong = append(wrong, fmt.Sprintf(f, a...)) }
	sec := func(d time.Duration) int { return int(d.Seconds()) }
	quietLine := func(from, to time.Duration) bool { return w.downDuring(from, to) == 0 }
	settled := func(at time.Duration) bool {
		return w.restart == 0 || at < w.restart-10*time.Minute || at > w.restart+w.off+10*time.Minute
	}
	for _, t := range w.targets {
		for _, i := range o.incidents {
			if i.name != t.name || !t.named || t.machine == "nas" || t.machine == "den" || t.died > 0 && i.opened >= t.died {
				continue
			}
			window := time.Duration(w.fails*w.interval+12*w.retries+80) * time.Second
			if !quietLine(i.opened-window, i.opened) {
				continue
			}
			whole, part := false, false
			for _, b := range w.dns {
				if b.domain == "" && b.from < i.opened && b.to > i.opened-window {
					whole = true
				}
				if b.domain != "" && strings.HasSuffix(t.key, b.domain) && b.from < i.opened && b.to > i.opened-15*time.Second {
					part = true
				}
			}
			if !part && (!whole || w.livingDomains(t, i.opened-window) >= 2) {
				say("A: %s is healthy, alert at %d, %d domains lived", t.name, sec(i.opened), w.livingDomains(t, i.opened-window))
			}
		}
		if t.died == 0 || w.undecidable(t) || !settled(t.died) || w.usually(t) > 20*time.Minute {
			continue
		}
		from := t.died
		if only := w.single && t.machine == "a"; !t.host || only {
			for range 9 {
				for _, b := range w.dns {
					if (only && b.domain == "" || muted(w.dns, t.key, b.from) && strings.HasSuffix(t.key, b.domain)) && b.from < from+w.usually(t)+20*time.Second && b.to > from {
						from = b.to
					}
				}
			}
		}
		limit := from + w.usually(t) + 20*time.Second + w.confusion(t)
		if w.single && t.machine == "a" {
			limit += time.Minute
		}
		if limit > w.end || !quietLine(t.died-3*time.Minute, limit) {
			continue
		}
		first := time.Duration(0)
		for _, i := range o.incidents {
			if i.name == t.name && (i.resolved == 0 || i.resolved > t.died) && first == 0 {
				first = max(i.opened, 1)
			}
		}
		if first == 0 || first > limit {
			say("B: %s died at %d, reported at %d, strict limit %d", t.name, sec(t.died), sec(first), sec(limit))
		}
	}
	for i, line := range o.history {
		f := strings.Fields(line)
		n, _ := strconv.Atoi(f[0])
		at := time.Duration(n) * time.Second
		if f[1] != "hub_offline" {
			continue
		}
		named := slices.ContainsFunc(w.dns, func(b blackout) bool { return b.from <= at+5*time.Second && b.to > at-20*time.Second }) || w.how.slow > 0
		cut := w.downDuring(at-2*time.Minute, max(o.back(i, w.end), at+2*time.Minute+time.Duration(w.interval)*time.Second)) > 0
		deaths := 0
		for _, t := range slices.Concat(w.targets, w.primary) {
			if t.died > 0 && t.died < at+5*time.Second {
				deaths++
			}
		}
		if !named && !cut && deaths == 0 {
			say("E: offline at %d with no cut, no DNS fault and nobody dead", n)
		}
	}
	if n := len(o.history); n > 0 && strings.Contains(o.history[n-1], "hub_offline") && !slices.ContainsFunc(w.dns, func(b blackout) bool { return b.to > w.end-time.Minute }) && quietLine(w.end-4*time.Minute, w.end) {
		alive := 0
		for _, p := range w.primary {
			if p.died == 0 {
				alive++
			}
		}
		if alive > 0 {
			say("G: still offline at the end, %s", o.history[n-1])
		}
	}
	for host, all := range o.told {
		about := 0
		for _, m := range all {
			if len(m.ids) == 0 {
				about++
			}
		}
		if about > 2+int(w.end/(30*time.Minute)) {
			say("F: %d messages without an alert on %s", about, host)
		}
	}
	return wrong
}
