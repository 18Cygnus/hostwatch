package notify_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
)

const titlePrefixes = "Still firing: |Recovered: "

type storm struct {
	*queueWorld
	mu         sync.Mutex
	r          *rand.Rand
	channels   []string
	topics     map[string]string
	names      map[string]string
	incidents  []string
	urgencies  map[string]string
	modes      map[string]int
	queued     int
	crashes    int
	remembered map[string]int
	rebooted   time.Duration
	broken     string
	violations []string
	acked      map[string]bool
	void       map[string]bool
}

func (s *storm) fail(format string, args ...any) {
	s.violations = append(s.violations, fmt.Sprintf(format, args...))
}

func (s *storm) reply(topic string) (int, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.modes[topic] {
	case 1:
		return 500, ""
	case 2:
		return 0, ""
	case 3:
		return 404, ""
	case 4:
		return 429, strconv.Itoa(s.r.IntN(4000))
	case 5:
		if s.r.IntN(2) == 0 {
			return 500, ""
		}
	}
	return 200, ""
}

func (s *storm) leaving(topic, title string) {
	fields := strings.Fields(cutPrefixes(title))
	if len(fields) != 3 {
		return
	}
	kind, incident := fields[1], fields[2]
	s.mu.Lock()
	defer s.mu.Unlock()
	if kind != "resolved" && s.void[topic+incident] {
		s.fail("A1: %s of an alert acknowledged before %s heard of it", kind, topic)
	}
	if number, err := strconv.Atoi(fields[0]); err == nil {
		if early := s.scalar(s.db.Metrics, `WITH q AS (SELECT *, kind <> 'resolved' AND payload_json ->> 'urgency' = 'wake' AS wakes
			FROM notification_outbox WHERE state = 'pending')
			SELECT count(*) FROM q x JOIN q y ON y.channel_id = x.channel_id AND y.id <> x.id WHERE x.id = ?1 AND (
			y.wakes = x.wakes AND x.attempts = 0 AND (y.attempts > 0
				OR y.next_attempt_at <= ?2 AND (y.next_attempt_at, y.id) < (x.next_attempt_at, x.id))
			OR y.wakes > x.wakes AND y.next_attempt_at <= ?2 AND (y.attempts > 0
				OR NOT EXISTS (SELECT 1 FROM q r WHERE r.channel_id = y.channel_id AND r.wakes AND r.attempts > 0)))`,
			number, s.clock.Now().Unix()); early != "0" {
			s.fail("N3: row %d left for %s ahead of %s rows", number, topic, early)
		}
	}
	if kind == "resolved" && s.status(incident) != "resolved" {
		s.fail("N5: a recovery of an open incident left for %s", topic)
	}
	if kind != "resolved" {
		if s.status(incident) == "resolved" {
			s.fail("N5: %s of a closed incident left for %s", kind, topic)
		}
		return
	}
	for _, earlier := range s.net.received() {
		if earlier.to == topic && earlier.status == 200 && (strings.HasSuffix(cutPrefixes(earlier.title), incident) || strings.Contains(earlier.title, " more alert")) {
			return
		}
	}
	s.fail("N5: a recovery left for %s, which never heard of the incident", topic)
}

func (s *storm) reboot() {
	now := s.clock.Now().Unix()
	s.remembered, s.rebooted = map[string]int{}, s.clock.Elapsed()
	for _, row := range s.queueWorld.rows(s.db.Metrics, `SELECT channel_id || ' ' || count(*) FROM notification_outbox
		WHERE state = 'sent' AND sent_at > ? AND sent_at <= ? GROUP BY channel_id`, now-60, now) {
		channel, count, _ := strings.Cut(row, " ")
		s.remembered[channel], _ = strconv.Atoi(count)
	}
	s.restart()
	s.net.life++
}

func (s *storm) channelAdd() {
	topic := "t" + strconv.Itoa(len(s.topics))
	id := s.queueWorld.channel(topic)
	s.channels, s.topics[topic], s.names[id] = append(s.channels, id), id, topic
}

func (s *storm) add(channel, incident, kind string, wait time.Duration) {
	s.queued++
	payload := fmt.Sprintf(`{"event":%q,"urgency":%q,"title":"%d %s %s"}`, kind, s.urgencies[incident], s.queued, kind, incident)
	s.enqueue(channel, incident, kind, wait, func(n *storemetrics.Notice) {
		n.Payload = []byte(payload)
		if kind == "mute_expired" {
			n.HeldSince = int64(s.queued)
		}
	})
}

func (s *storm) pick(from []string) string { return from[s.r.IntN(len(from))] }

func (s *storm) open() string {
	urgency := s.pick([]string{"wake", "today"})
	incident := s.incident(urgency)
	s.incidents, s.urgencies[incident] = append(s.incidents, incident), urgency
	return incident
}

func (s *storm) acknowledge(incident string) {
	s.ack(incident)
	s.acked[incident] = true
	for topic := range s.topics {
		s.void[topic+incident] = !slices.ContainsFunc(s.net.received(), func(p pushed) bool {
			return p.to == topic && p.status == 200 && (strings.HasSuffix(cutPrefixes(p.title), incident) || strings.Contains(p.title, " more alert"))
		})
	}
}

func (s *storm) status(incident string) string {
	return s.scalar(s.db.Hostwatch, "SELECT status FROM incidents WHERE id = ?", incident)
}

func (s *storm) move() {
	channel := s.pick(s.channels)
	switch op := s.r.IntN(21); {
	case op < 4:
		incident := s.open()
		for _, c := range s.channels {
			if c == channel || s.r.IntN(2) == 0 {
				s.add(c, incident, "firing", time.Duration(s.r.IntN(2))*30*time.Second)
			}
		}
	case op == 4 && len(s.incidents) > 0:
		s.add(channel, s.pick(s.incidents), s.pick([]string{"repeat", "mute_expired"}), 0)
	case op == 5 && len(s.incidents) > 0:
		incident := s.pick(s.incidents)
		if s.status(incident) != "resolved" {
			s.resolve(incident)
			for _, c := range s.channels {
				s.add(c, incident, "resolved", 0)
			}
		}
	case op == 6 && len(s.incidents) > 0:
		switch incident := s.pick(s.incidents); s.status(incident) {
		case "open":
			s.acknowledge(incident)
		case "resolved":
			for topic := range s.topics {
				delete(s.void, topic+incident)
			}
			s.reopen(incident)
			for _, c := range s.channels {
				s.add(c, incident, "firing", 0)
			}
		}
	case op == 16 && len(s.incidents) > 0:
		incident := s.pick(s.incidents)
		s.urgencies[incident] = s.pick([]string{"wake", "today"})
	case op == 7:
		s.modes[s.names[channel]] = s.r.IntN(6)
	case op == 8:
		s.config("UPDATE notification_channels SET enabled = ? WHERE id = ?", s.r.IntN(4) > 0, channel)
	case op == 9 && s.r.IntN(4) == 0:
		s.config("UPDATE notification_channels SET needs_reentry = 1 - needs_reentry WHERE id = ?", channel)
	case op == 10 && s.r.IntN(5) == 0:
		s.config("DELETE FROM notification_channels WHERE id = ?", channel)
		s.channels = s.queueWorld.rows(s.db.Hostwatch, "SELECT id FROM notification_channels ORDER BY id")
		s.channelAdd()
	case op == 11 && s.r.IntN(3) == 0:
		s.clock.jump(time.Duration(s.r.IntN(5)-2) * time.Hour)
	case op == 12:
		if s.broken != "" {
			s.crashes++
		}
		s.reboot()
	case op == 13 && s.broken == "":
		s.out.SendAndForget(s.ctx, s.clock.Elapsed())
		s.crashes++
		s.reboot()
	case op == 14:
		s.heal()
		if s.r.IntN(2) == 0 {
			if s.broken = s.pick([]string{"hostwatch", "metrics"}); s.broken == "hostwatch" {
				s.config(refuse("INSERT ON incident_events"))
			} else {
				s.metrics(refuse("UPDATE ON notification_outbox"))
			}
		}
	case op == 15 && s.r.IntN(6) == 0:
		for range 40 {
			s.add(channel, s.open(), "firing", 0)
		}
	default:
		s.clock.Advance(s.pickDuration())
	}
}

func (s *storm) pickDuration() time.Duration {
	return []time.Duration{time.Second, 10 * time.Second, 30 * time.Second, time.Minute, 10 * time.Minute, time.Hour}[s.r.IntN(6)]
}

func (s *storm) heal() {
	switch s.broken {
	case "hostwatch":
		s.config("DROP TRIGGER refused")
	case "metrics":
		s.metrics("DROP TRIGGER refused")
	}
	s.broken = ""
}

func (s *storm) progress() {
	if s.broken != "" {
		return
	}
	now := s.clock.Now().Unix()
	for _, head := range s.queueWorld.rows(s.db.Metrics, `WITH q AS (SELECT *, kind <> 'resolved' AND payload_json ->> 'urgency' = 'wake' AS wakes
			FROM notification_outbox WHERE state = 'pending')
		SELECT channel_id || ' ' || min(next_attempt_at) FROM q o
		WHERE attempts > 0 OR next_attempt_at <= ? AND NOT EXISTS (SELECT 1 FROM q r
			WHERE r.attempts > 0 AND r.channel_id = o.channel_id AND r.wakes = o.wakes)
		GROUP BY channel_id, wakes`, now) {
		channel, next, _ := strings.Cut(head, " ")
		at, err := strconv.ParseInt(next, 10, 64)
		if err != nil {
			s.t.Fatal(err)
		}
		recent := 0
		for _, p := range s.net.received() {
			if p.to == s.names[channel] && s.clock.Elapsed()-p.at < time.Minute+2*time.Second {
				recent++
			}
		}
		if s.clock.Elapsed()-s.rebooted < time.Minute+2*time.Second {
			recent += s.remembered[channel]
		}
		if at <= now && recent < 30 {
			s.fail("N4: a due message waits on %s (%d sent in the last minute)", s.names[channel], recent)
		}
	}
}

func (s *storm) judge() {
	for _, row := range s.queueWorld.rows(s.db.Metrics, `SELECT id || '|' || state || '|' || coalesce(last_error, '') || '|' || incident_id || '|' || channel_id
		FROM notification_outbox WHERE state NOT IN ('sent', 'failed', 'dropped') OR (state <> 'sent' AND last_error IS NULL)`) {
		s.fail("N1: %s", row)
	}
	for _, incident := range s.queueWorld.rows(s.db.Metrics, "SELECT DISTINCT incident_id FROM notification_outbox WHERE last_error = ?", storeconfig.Acknowledged) {
		if !s.acked[incident] {
			s.fail("A2: a message of %s was dropped as acknowledged and nobody did", incident)
		}
	}
	rows := s.queueWorld.rows(s.db.Metrics, "SELECT incident_id || ' ' || count(*) FROM notification_outbox GROUP BY incident_id")
	for _, line := range rows {
		incident, count, _ := strings.Cut(line, " ")
		expected, _ := strconv.Atoi(count)
		traces, _ := strconv.Atoi(s.scalar(s.db.Hostwatch, `SELECT count(*) FROM incident_events WHERE incident_id = ?
			AND (type IN ('notified', 'repeated', 'notification_failed') OR (type = 'note' AND text LIKE '% not sent%'))`, incident))
		if traces < expected {
			s.fail("N1: %d rows and %d endings in the timeline of %s", expected, traces, incident)
		}
	}
	delivered := map[int]int{}
	got := s.net.received()
	for _, topic := range s.names {
		var accepted []pushed
		recovered := map[string]int{}
		for _, message := range got {
			if message.to != topic {
				continue
			}
			if message.status == 200 {
				accepted = append(accepted, message)
			}
			number, err := strconv.Atoi(strings.Fields(cutPrefixes(message.title))[0])
			if err != nil || strings.Contains(message.title, " more alert") {
				continue
			}
			if fields := strings.Fields(cutPrefixes(message.title)); fields[1] == "resolved" {
				recovered[fields[2]] = number
			} else if number < recovered[fields[2]] {
				s.fail("N5: %s got row %d of an incident after its recovery, row %d", topic, number, recovered[fields[2]])
			}
			if message.status == 200 {
				delivered[number]++
			}
		}
		for i := 30 + s.crashes; i < len(accepted); i++ {
			if before := accepted[i-30-s.crashes]; accepted[i].life == before.life && accepted[i].at-before.at < time.Minute {
				s.fail("N6: more than 30 in a minute on %s", topic)
			}
		}
	}
	summaries := 0
	for _, message := range got {
		if strings.Contains(message.title, " more alert") && message.status == 200 {
			summaries++
		}
	}
	for _, line := range s.queueWorld.rows(s.db.Metrics, "SELECT id || ' ' || state FROM notification_outbox") {
		id, state, _ := strings.Cut(line, " ")
		number, _ := strconv.Atoi(id)
		switch {
		case state == "sent" && delivered[number] == 0 && summaries == 0:
			s.fail("N2: row %d is sent and nothing arrived", number)
		case delivered[number] > 1+s.crashes:
			s.fail("N2: row %d arrived %d times with %d crashes", number, delivered[number], s.crashes)
		case state != "sent" && delivered[number] > 0 && s.crashes == 0:
			s.fail("N2: row %d arrived and is %s", number, state)
		}
	}
}

func cutPrefixes(title string) string {
	for _, prefix := range strings.Split(titlePrefixes, "|") {
		title = strings.TrimPrefix(title, prefix)
	}
	return strings.TrimSuffix(title, " (mute ended)")
}

func TestL6_1_N1ToN6_ARY142_6_TheDeliveryLawsHoldOverRandomSequences(t *testing.T) {
	t.Parallel()
	sequences := 60
	if n, err := strconv.Atoi(os.Getenv("HW_LAW_SEQUENCES")); err == nil {
		sequences = n
	}
	base := newQueueWorld(t)
	for seed := range sequences {
		base.metrics("DELETE FROM notification_outbox")
		base.config("DELETE FROM incidents")
		base.config("DELETE FROM notification_channels")
		base.clock = &wall{Fake: testkitClock()}
		base.net = &network{clock: base.clock}
		s := &storm{queueWorld: base, r: rand.New(rand.NewPCG(uint64(seed), 46)), topics: map[string]string{}, names: map[string]string{},
			modes: map[string]int{}, urgencies: map[string]string{}, acked: map[string]bool{}, void: map[string]bool{}}
		base.restart()
		s.net.during = s.leaving
		s.net.answers(s.reply)
		for range 3 {
			s.channelAdd()
		}
		for range 60 {
			s.move()
			s.step()
			s.progress()
		}
		s.heal()
		clear(s.modes)
		s.clock.jump(-s.clock.shift)
		for range 40 {
			s.advance(time.Minute)
		}
		for range 4 {
			s.advance(time.Hour)
		}
		s.judge()
		if t.Failed() || len(s.violations) > 0 {
			t.Fatalf("seed %d:\n%s", seed, strings.Join(s.violations[:min(len(s.violations), 8)], "\n"))
		}
	}
}
