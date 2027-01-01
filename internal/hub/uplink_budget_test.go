package hub

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

func (w *world) budget(o outcomeOf) (wrong []string) {
	say := func(f string, a ...any) { wrong = append(wrong, fmt.Sprintf(f, a...)) }
	named := 0
	for _, t := range w.targets {
		if t.named && !t.host {
			named++
		}
	}
	everyone := slices.Concat(w.targets, w.primary)
	for from := 4 * time.Minute; from+time.Minute <= w.end; from += time.Minute {
		to := from + time.Minute
		during := func(all []time.Duration) (n int) {
			for _, at := range all {
				if at >= from && at < to {
					n++
				}
			}
			return n
		}
		changed := func(ago time.Duration) bool {
			near := func(at time.Duration) bool { return at > from-ago && at < to }
			return slices.ContainsFunc(w.cuts, func(c span) bool { return near(c.from) || near(c.to) }) ||
				slices.ContainsFunc(w.dns, func(b blackout) bool { return near(b.from) || near(b.to) }) ||
				slices.ContainsFunc(w.away, func(a span) bool { return near(a.from) || near(a.to) }) ||
				slices.ContainsFunc(everyone, func(t *target) bool { return t.died > 0 && near(t.died) }) ||
				w.restart > 0 && near(w.restart+w.off)
		}
		allOut := slices.ContainsFunc(w.dns, func(b blackout) bool { return b.domain == "" && b.from < from && b.to > to })
		someOut := slices.ContainsFunc(w.dns, func(b blackout) bool { return b.from < to && b.to > from })
		runs := max(1, 60/w.interval)
		connections, questions := 56, 4*(w.retries+2)*named*(runs+1)+200
		switch {
		case changed(5 * time.Minute):
		case allOut && w.how.slow == 0 && w.domains(from) > 1:
			connections, questions = 20, 8*named/5+200
			if w.downDuring(from, to) > 0 {
				connections = 56
			}
		case !changed(w.end) && !w.missed && w.late == 0:
			connections, questions = 0, 2*named*runs+200
		case !someOut && w.downDuring(from, to) == 0:
			connections = 36 + 2*len(w.primary)
		}
		if got := during(o.dials); got > connections {
			say("h: %d connections in the minute from %d, at most %d", got, int(from.Seconds()), connections)
		}
		if got := during(o.asked); got > questions {
			say("h: %d questions to the DNS in the minute from %d, at most %d", got, int(from.Seconds()), questions)
		}
	}
	for _, line := range o.history {
		at := time.Duration(0)
		if n, _ := fmt.Sscanf(line, "%d", &at); n != 1 || !strings.Contains(line, "lost its internet") {
			continue
		}
		at *= time.Second
		alive := slices.ContainsFunc(everyone, func(t *target) bool {
			return !t.host && !t.ping && t.machine != "nas" && t.machine != "den" && (t.died == 0 || t.died > at+3*time.Minute)
		})
		if alive && w.downDuring(at-time.Minute, at+3*time.Minute) == 0 {
			say("h: lost its internet at %d while the line is there and somebody answers", int(at.Seconds()))
		}
	}
	return wrong
}

func (w *world) domains(at time.Duration) int {
	seen := map[string]bool{}
	for _, t := range slices.Concat(w.targets, w.primary) {
		if t.named && !t.host && t.machine != "nas" && t.machine != "den" && !slices.ContainsFunc(w.dns, func(b blackout) bool {
			return b.domain != "" && strings.HasSuffix(t.key, b.domain) && b.from < at
		}) {
			seen[domainOf(t.key)] = true
		}
	}
	return len(seen)
}
