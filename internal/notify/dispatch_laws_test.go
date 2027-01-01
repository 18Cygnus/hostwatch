package notify_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const (
	cpuBusy      = "rul_01JFSEED000000000000000007"
	lawInterval  = 299 * time.Second
	lawStep      = 15 * time.Second
	lawRemindMin = 300
)

var linked = regexp.MustCompile(`/#/incidents/(inc_[0-9A-Z]{26})`)

type lawHost struct {
	id        string
	up        bool
	disk, cpu float64
	data      float64
}

type lawCheck struct {
	id            string
	failing       bool
	fails, passes int
}

type lawRow struct {
	elapsed       time.Duration
	wall          int64
	kind, channel string
}

type law struct {
	*queueWorld
	r          *rand.Rand
	engine     *alert.Engine
	d          *dispatch.Dispatcher
	hosts      []*lawHost
	checks     []*lawCheck
	channels   []string
	topics     map[string]string
	broken     string
	jumped     bool
	seenRow    int64
	rows       map[string][]lawRow
	heard      int
	told       map[string]bool
	alerted    map[string]time.Duration
	woke       map[string]time.Duration
	tried      map[string]bool
	accepted   map[string]int
	crashes    int
	ticks      int
	mentions   int
	violations []string
	mutes      bool
	ended      map[string]int
	digested   map[string]string
	afterMute  map[string]string
	reached    map[string]bool
	acked      map[string]bool
	void       map[string]bool
}

func (s *law) fail(format string, args ...any) {
	s.violations = append(s.violations, fmt.Sprintf("t=%s "+format, append([]any{s.clock.Elapsed()}, args...)...))
}

func (s *law) boot() {
	s.restart()
	s.engine = alert.New(s.db, s.clock, s.clock, func(string, any) {}, discard)
	s.d = dispatch.New(s.db, s.clock, alert.Silencer{}, func() { s.out.Wake() }, func(string, any) {}, discard)
	s.d.Firing = s.engine.Firing
}

func (s *law) crash() {
	s.crashes++
	clear(s.alerted)
	clear(s.woke)
	s.boot()
	s.net.life++
}

func (s *law) addChannel() {
	topic := "t" + strconv.Itoa(len(s.topics))
	id := s.queueWorld.channel(topic)
	s.channels, s.topics[id], s.topics[topic] = append(s.channels, id), topic, id
}

func newLaw(t *testing.T, base *queueWorld, seed uint64) *law {
	for _, table := range []string{"maintenance_windows", "silences", "incidents", "notification_channels", "hosts", "checks"} {
		base.config("DELETE FROM " + table)
	}
	for _, table := range []string{"notification_outbox", "host_presence", "host_samples", "host_disks_1m", "check_state", "hub_events"} {
		base.metrics("DELETE FROM " + table)
	}
	base.config("UPDATE alert_rules SET enabled = id IN (?, ?, ?, ?), notify_on_clear = 1, remind_every_seconds = 14400", hostOffline, checkFails, diskFull, cpuBusy)
	for rule, urgency := range map[string]string{hostOffline: "wake", checkFails: "wake", diskFull: "today", cpuBusy: "log"} {
		base.config("UPDATE alert_rules SET urgency = ? WHERE id = ?", urgency, rule)
	}
	base.config("UPDATE hub_settings SET public_url = 'https://hub.example', timezone = 'UTC', quiet_enabled = 0, created_at = ?", testkit.Epoch.Unix())
	base.clock = &wall{Fake: testkitClock()}
	base.net = &network{clock: base.clock}
	s := &law{queueWorld: base, r: rand.New(rand.NewPCG(seed, 47)), topics: map[string]string{}, rows: map[string][]lawRow{},
		told: map[string]bool{}, alerted: map[string]time.Duration{}, woke: map[string]time.Duration{}, tried: map[string]bool{},
		accepted: map[string]int{}, ended: map[string]int{}, digested: map[string]string{}, afterMute: map[string]string{},
		reached: map[string]bool{}, acked: map[string]bool{}, void: map[string]bool{}}
	for i := range 3 {
		h := &lawHost{id: testkit.HostID(i + 1), up: true, disk: 20, cpu: 10}
		s.hosts = append(s.hosts, h)
		s.config("INSERT INTO hosts (id, name, agent_secret_hash, created_at) VALUES (?, ?, ?, ?)", h.id, "h"+strconv.Itoa(i), fmt.Sprintf("%064d", i), testkit.Epoch.Unix())
	}
	for i := range 3 {
		c := &lawCheck{id: "chk_" + fmt.Sprintf("%026d", i+1)}
		var host any
		if i == 0 {
			host = s.hosts[0].id
		}
		s.checks = append(s.checks, c)
		s.config("INSERT INTO checks (id, name, type, target, host_id) VALUES (?, ?, 'icmp', 'example.test', ?)", c.id, "c"+strconv.Itoa(i), host)
	}
	s.boot()
	s.seenRow = 0
	for range 1 + s.r.IntN(2) {
		s.addChannel()
	}
	return s
}

func (s *law) tick() {
	s.ticks++
	now := s.clock.Now().Unix()
	for _, h := range s.hosts {
		if !h.up {
			continue
		}
		s.metrics(`INSERT INTO host_presence (host_id, first_seen_at, last_seen_at, reported_interval_seconds) VALUES (?1, ?2, ?2, 15)
			ON CONFLICT (host_id) DO UPDATE SET last_seen_at = ?2`, h.id, now)
		total, used, uptime, cpu := int64(1000), int64(h.disk*100), int64(100_000), h.cpu
		disks := []proto.Disk{{Mount: "/", TotalBytes: 10000, UsedBytes: &used}}
		if h.data > 0 {
			disks = append(disks, proto.Disk{Mount: "/data", TotalBytes: 10000, UsedBytes: new(int64(h.data * 100))})
		}
		s.metrics("INSERT OR REPLACE INTO host_samples (host_id, ts, agent_ts, cpu_pct, disk_used_pct) VALUES (?1, ?2, ?2, ?3, ?4)", h.id, now, cpu, h.disk)
		for _, d := range disks {
			s.metrics("INSERT OR REPLACE INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES (?, ?, ?, ?, ?)", h.id, d.Mount, now-now%60, d.UsedBytes, d.TotalBytes)
		}
		s.engine.Poke(h.id, &proto.Sample{TS: s.clock.Now().Truncate(time.Second), CPUPct: &cpu, MemTotalBytes: &total, MemAvailableBytes: &total,
			UptimeSeconds: &uptime, Disks: disks})
	}
	if s.ticks%2 == 0 {
		for _, c := range s.checks {
			if c.failing {
				c.fails, c.passes = c.fails+1, 0
			} else {
				c.fails, c.passes = 0, c.passes+1
			}
			s.metrics(`INSERT INTO check_state (check_id, state_since, consecutive_failures, consecutive_successes, last_result_at) VALUES (?1, ?2, ?3, ?4, ?2)
				ON CONFLICT (check_id) DO UPDATE SET consecutive_failures = ?3, consecutive_successes = ?4, last_result_at = ?2`, c.id, now, c.fails, c.passes)
		}
	}
	if err := s.engine.Evaluate(s.ctx, true); err != nil && s.broken == "" {
		s.t.Fatal(err)
	}
	s.release()
	s.queued()
	s.step()
	s.delivered()
	s.progress()
	s.clock.Advance(lawStep)
}

func (s *law) elapse(d time.Duration) {
	for passed := time.Duration(0); passed < d; passed += lawStep {
		s.tick()
	}
}

func (s *law) fact(incident string) (status, reason, urgency, group string, reopened, clears bool) {
	f := strings.Split(s.scalar(s.db.Hostwatch, `SELECT i.status || '|' || coalesce(i.resolve_reason, '') || '|' ||
		iif(i.urgency = 'log' OR r.urgency = 'log', 'log', r.urgency) || '|' || coalesce(i.host_id, 'hub') || '|' || (i.reopened_count > 0) || '|' || r.notify_on_clear
		FROM incidents i JOIN alert_rules r ON r.id = i.rule_id WHERE i.id = ?`, incident), "|")
	return f[0], f[1], f[2], f[3], f[4] == "1", f[5] == "1"
}

func (s *law) queued() {
	due, early := map[string]bool{}, map[string]string{}
	defer func() {
		for message, why := range early {
			if !due[message] {
				s.fail("%s", why)
			}
		}
	}()
	for _, line := range s.queueWorld.rows(s.db.Metrics, `SELECT id || '|' || incident_id || '|' || channel_id || '|' || kind || '|' || group_key || '|' || created_at
		|| '|' || (hold_until IS NOT NULL) || '|' || coalesce(payload_json ->> 'urgency', '') FROM notification_outbox WHERE id > ? ORDER BY id`, s.seenRow) {
		f := strings.Split(line, "|")
		if quiet := s.quiet(); f[6] == "1" != (quiet && f[7] == "today") {
			s.fail("S4: a %s row is held %s while quiet hours are %v", f[7], f[6], quiet)
		}
		s.seenRow, _ = strconv.ParseInt(f[0], 10, 64)
		incident, channel, kind := f[1], f[2], f[3]
		created, _ := strconv.ParseInt(f[5], 10, 64)
		status, reason, urgency, group, reopened, clears := s.fact(incident)
		key := incident + " " + channel
		before := s.rows[key]
		s.rows[key] = append(before, lawRow{s.clock.Elapsed(), created, kind, channel})
		if urgency == "log" {
			s.fail("D1: %s queued for a log alert", kind)
		}
		if f[4] != group {
			s.fail("D5: group %s for a subject in %s", f[4], group)
		}
		if waiting := s.scalar(s.db.Metrics, `SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND channel_id = ?
			AND kind IN ('firing', 'repeat') AND state = 'pending'`, incident, channel); kind != "resolved" && waiting > "1" {
			s.fail("D3: %s reminders in the queue at once", waiting)
		}
		switch kind {
		case "firing":
			if status != "open" || reopened {
				s.fail("D2: firing queued for an incident that is %s, reopened %v", status, reopened)
			}
			for other, rows := range s.rows {
				if strings.HasPrefix(other, incident+" ") {
					for i, row := range rows {
						if row.kind == "firing" && row.elapsed != s.clock.Elapsed() || other == key && i < len(rows)-1 {
							s.fail("D1 D8: a second firing of %s", incident)
						}
					}
				}
			}
		case "repeat":
			if status != "open" {
				s.fail("D3: reminder queued for an incident that is %s", status)
			}
		case "mute_expired":
			if status != "open" || s.covered(incident) {
				s.fail("S1 S3: a mute message queued for an incident that is %s, covered %v", status, s.covered(incident))
			}
		case "resolved":
			if status != "resolved" || reason != "recovered" || !clears {
				s.fail("D4: recovery queued for an incident that is %s %s, notify on clear %v", status, reason, clears)
			}
			if n := len(before); n > 0 && before[n-1].kind == "resolved" && s.scalar(s.db.Metrics, `SELECT state FROM notification_outbox
				WHERE incident_id = ? AND channel_id = ? AND id < ? ORDER BY id DESC LIMIT 1`, incident, channel, s.seenRow) != "dropped" {
				s.fail("D4: a second recovery")
			}
		}
		if kind != "resolved" && kind != "mute_expired" {
			message, soon := channel+" "+group+" "+urgency, ""
			for _, row := range slices.Backward(before) {
				if row.kind != "resolved" {
					if s.clock.Elapsed()-row.elapsed < lawRemindMin*time.Second && created-row.wall < lawRemindMin {
						soon = fmt.Sprintf("D3 D7: a message only to remind %s after the one before (%ds on the clock)", s.clock.Elapsed()-row.elapsed, created-row.wall)
					}
					break
				}
			}
			if soon == "" || s.scalar(s.db.Metrics, `SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND channel_id = ?
				AND id < ? AND state IN ('sent', 'pending') AND created_at > ?`, incident, channel, s.seenRow, created-lawRemindMin) == "0" {
				due[message] = true
			} else {
				s.mentions++
				early[message] = soon
			}
		}
	}
}

func (s *law) delivered() {
	got := s.net.received()
	for _, m := range got[s.heard:] {
		var incidents []string
		for _, found := range linked.FindAllStringSubmatch(m.body, -1) {
			if !slices.Contains(incidents, found[1]) {
				incidents = append(incidents, found[1])
			}
		}
		for _, incident := range incidents {
			if !digested(m.title) && !strings.HasPrefix(m.title, "Recovered: ") && s.void[m.to+incident] {
				s.fail("A1: %q to %s, which had not heard of %s when it was acknowledged", m.title, m.to, incident)
			}
			s.reached[m.to+incident] = s.reached[m.to+incident] || m.status == 200
		}
		if digested(m.title) {
			if len(incidents) > 0 && !strings.Contains(m.body, "more not shown") && !slices.ContainsFunc(incidents, func(id string) bool {
				status, _, _, _, _, _ := s.fact(id)
				return s.scalar(s.db.Hostwatch, "SELECT acked_at IS NULL FROM incidents WHERE id = ?", id) == "1" ||
					status == "resolved" && (s.told[m.to+id] || s.summed(m.to))
			}) {
				s.fail("A3: a digest of nothing but acknowledged alerts to %s", m.to)
			}
			day := s.local().Format(time.DateOnly) + " " + s.scalar(s.db.Hostwatch, "SELECT timezone FROM hub_settings")
			if m.status == 200 && s.digested[m.to] == day && !s.jumped && s.crashes == 0 {
				s.fail("S5: a second digest to %s on %s", m.to, day)
			}
			for _, incident := range incidents {
				if m.status == 200 {
					s.once(m.to, incident, "digest")
					s.digested[m.to], s.told[m.to+incident] = day, true
					if status, _, _, _, _, _ := s.fact(incident); status != "resolved" && s.covered(incident) {
						s.fail("S1: a digest reached %s while %s is muted", m.to, incident)
					}
				} else {
					s.tried[m.to+incident] = true
				}
			}
			continue
		}
		if strings.Contains(m.title, " more alert") {
			for _, incident := range incidents {
				status, _, _, group, _, _ := s.fact(incident)
				switch {
				case m.status != 200:
					s.tried[m.to+incident] = true
				case status != "resolved":
					s.alerted[m.to+group] = m.at
					if m.priority == "5" {
						s.woke[m.to+group] = m.at
					}
				}
			}
			continue
		}
		recovery, reminder := strings.HasPrefix(m.title, "Recovered: "), strings.HasPrefix(m.title, "Still firing: ")
		if strings.HasPrefix(m.title, "Still firing:  (mute ended)") && m.status == 200 && len(incidents) == 1 {
			s.ended[m.to+" "+incidents[0]]++
			s.once(m.to, incidents[0], "mute message")
		}
		retry := slices.ContainsFunc(incidents, func(id string) bool { return s.tried[m.to+id] })
		var groups []string
		for _, incident := range incidents {
			status, reason, urgency, group, _, clears := s.fact(incident)
			groups = append(groups, group)
			switch {
			case urgency == "log":
				s.fail("D1: a log alert reached %s", m.to)
			case recovery && (status != "resolved" || reason != "recovered" || !clears):
				s.fail("D4: recovery of an incident that is %s %s, notify on clear %v", status, reason, clears)
			case recovery && !s.told[m.to+incident] && !s.summed(m.to):
				s.fail("D4: recovery to %s, which never heard of %s", m.to, incident)
			case !recovery && status == "resolved":
				s.fail("D7: firing of a recovered incident to %s", m.to)
			case reminder && status != "open":
				s.fail("D3: reminder of an incident that is %s", status)
			}
			if !recovery && m.status == 200 && s.covered(incident) {
				s.fail("S1: %q reached %s while %s is muted", m.title, m.to, incident)
			}
			if m.status != 200 {
				s.tried[m.to+incident] = true
			} else if !recovery {
				s.told[m.to+incident] = true
			}
		}
		if m.status != 200 {
			continue
		}
		s.accepted[m.to]++
		if recovery || len(incidents) == 0 {
			continue
		}
		since := s.alerted
		if m.priority == "5" {
			since = s.woke
		}
		for _, group := range groups {
			if last, ok := since[m.to+group]; ok && !retry && group != "hub" && m.at-last < lawInterval {
				s.fail("D5 D6: %q to %s for %s %s after the message before", m.title, m.to, group, m.at-last)
			}
		}
		for _, group := range groups {
			s.alerted[m.to+group] = m.at
			if m.priority == "5" {
				s.woke[m.to+group] = m.at
			}
		}
	}
	s.heard = len(got)
}

func (s *law) summed(topic string) bool {
	return slices.ContainsFunc(s.net.received(), func(p pushed) bool { return p.to == topic && strings.Contains(p.title, " more alert") })
}

func (s *law) progress() {
	if s.broken != "" {
		return
	}
	for _, line := range s.queueWorld.rows(s.db.Metrics, `SELECT channel_id || '|' || group_key || '|' || (payload_json ->> 'urgency' = 'wake') || '|' || incident_id
		FROM notification_outbox o WHERE state = 'pending' AND attempts = 0 AND kind <> 'resolved' AND hold_until IS NULL AND next_attempt_at <= ?
		AND NOT EXISTS (SELECT 1 FROM notification_outbox r WHERE r.channel_id = o.channel_id AND r.state = 'pending' AND r.attempts > 0)`,
		s.clock.Now().Unix()) {
		f := strings.Split(line, "|")
		topic, since := s.topics[f[0]], s.alerted
		if f[2] == "1" {
			since = s.woke
		}
		if last, ok := since[topic+f[1]]; ok && f[1] != "hub" && s.clock.Elapsed()-last < lawInterval+2*lawStep {
			continue
		}
		if f[1] != "hub" && s.scalar(s.db.Metrics, `SELECT count(*) FROM notification_outbox WHERE channel_id = ? AND group_key = ? AND state = 'sent'
			AND sent_at > ? AND (payload_json ->> 'urgency' = 'wake') >= CAST(? AS INTEGER)`, f[0], f[1], s.clock.Now().Unix()-int64((lawInterval+2*lawStep)/time.Second), f[2]) != "0" {
			continue
		}
		recent := 0
		for _, p := range s.net.received() {
			if p.to == topic && s.clock.Elapsed()-p.at < 2*time.Minute {
				recent++
			}
		}
		if recent < 30 && s.crashes == 0 {
			s.fail("D6: a due message for %s on %s is still waiting", f[1], topic)
		}
	}
}

func (s *law) heal() {
	switch s.broken {
	case "events":
		s.config("DROP TRIGGER refused")
	case "schedule":
		s.config("DROP TRIGGER refused")
	case "enqueue", "settle":
		s.metrics("DROP TRIGGER refused")
	}
	s.broken = ""
}

func refuseWrite(on string) string {
	return "CREATE TRIGGER refused BEFORE " + on + " BEGIN SELECT RAISE(ABORT, 'refused'); END"
}

func (s *law) incident(where string) string {
	found := s.queueWorld.rows(s.db.Hostwatch, "SELECT id FROM incidents WHERE "+where+" ORDER BY id")
	if len(found) == 0 {
		return ""
	}
	return found[s.r.IntN(len(found))]
}

func (s *law) move() {
	h, c := s.hosts[s.r.IntN(len(s.hosts))], s.checks[s.r.IntN(len(s.checks))]
	rule := []string{hostOffline, checkFails, diskFull, cpuBusy}[s.r.IntN(4)]
	channel := s.channels[s.r.IntN(len(s.channels))]
	now := s.clock.Now().Unix()
	ops := 32
	if s.mutes {
		ops = 56
	}
	switch op := s.r.IntN(ops); {
	case op < 4:
		h.up = !h.up
	case op < 6:
		h.disk = []float64{20, 99}[s.r.IntN(2)]
	case op == 6:
		h.cpu = []float64{10, 99}[s.r.IntN(2)]
	case op < 10:
		c.failing = !c.failing
	case op == 10:
		if id := s.incident("status = 'open'"); id != "" && s.broken != "events" {
			s.ack(id)
			s.config("INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, ?, 'acknowledged', 'Acknowledged')",
				ids.New(ids.IncidentEvent, s.clock.Now()), id, now)
			s.acked[id] = true
			for _, topic := range s.topics {
				s.void[topic+id] = !s.reached[topic+id] && !s.summed(topic)
			}
		}
	case op == 11:
		if id := s.incident("status <> 'resolved'"); id != "" {
			s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual', manual_latch = 1, next_repeat_at = NULL, held_since = NULL WHERE id = ?", now, id)
		}
	case op == 12 && s.broken != "events":
		if id := s.incident(`status = 'resolved' AND NOT EXISTS (SELECT 1 FROM incidents o
			WHERE o.dedup_key = incidents.dedup_key AND o.status <> 'resolved')`); id != "" {
			if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
				i, err := storeconfig.IncidentByID(s.ctx, tx, id)
				if err != nil {
					return err
				}
				if err := storeconfig.ReopenIncident(s.ctx, tx, i, s.clock.Now()); err != nil {
					return err
				}
				return alert.Hold(s.ctx, tx, s.clock.Now(), id)
			}); err != nil {
				s.t.Fatal(err)
			}
			for _, topic := range s.topics {
				delete(s.void, topic+id)
			}
			s.config("INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, ?, 'reopened', 'Reopened')",
				ids.New(ids.IncidentEvent, s.clock.Now()), id, now)
		}
	case op == 13:
		s.net.answers(lawAnswers(s, channel))
	case op == 14:
		s.net.answers(nil)
	case op == 15:
		s.config("UPDATE notification_channels SET enabled = ? WHERE id = ?", s.r.IntN(3) > 0, channel)
	case op == 16 && len(s.channels) < 4:
		s.addChannel()
	case op == 17 && s.r.IntN(3) == 0 && len(s.channels) > 1:
		s.config("DELETE FROM notification_channels WHERE id = ?", channel)
		s.channels = slices.DeleteFunc(s.channels, func(id string) bool { return id == channel })
	case op == 18:
		s.config("UPDATE alert_rules SET notify_on_clear = ? WHERE id = ?", s.r.IntN(3) > 0, rule)
	case op == 19:
		s.config("UPDATE alert_rules SET remind_every_seconds = ? WHERE id = ?", []int{0, 60, 300, 900, 14400}[s.r.IntN(5)], rule)
	case op == 20:
		s.config("UPDATE alert_rules SET urgency = ? WHERE id = ?", []string{"wake", "today", "log"}[s.r.IntN(3)], rule)
	case op == 21:
		if s.r.IntN(2) == 0 {
			s.config("DELETE FROM alert_rule_channels WHERE rule_id = ? AND channel_id = ?", rule, channel)
		} else {
			s.config("INSERT INTO alert_rule_channels (rule_id, channel_id) VALUES (?, ?) ON CONFLICT DO NOTHING", rule, channel)
		}
	case op == 22 && s.r.IntN(2) == 0:
		s.clock.jump(time.Duration(s.r.IntN(5)-2) * time.Hour)
		s.jumped = true
	case op == 23:
		if s.broken == "" && !s.jumped {
			s.boot()
		} else {
			s.crash()
		}
	case op == 24 && s.broken == "" && s.scalar(s.db.Hostwatch, "SELECT count(*) FROM maintenance_windows") == "0":
		s.d.Dispatch(s.ctx)
		s.queued()
		s.clock.Advance(time.Minute)
		s.out.SendAndForget(s.ctx, s.clock.Elapsed())
		s.delivered()
		s.crash()
	case op == 25:
		s.heal()
		switch s.broken = []string{"", "events", "schedule", "enqueue", "settle"}[s.r.IntN(5)]; s.broken {
		case "events":
			s.config(refuseWrite("INSERT ON incident_events"))
		case "schedule":
			s.config(refuseWrite("UPDATE OF next_repeat_at ON incidents WHEN new.status = old.status"))
		case "enqueue":
			s.metrics(refuseWrite("INSERT ON notification_outbox"))
		case "settle":
			s.metrics(refuseWrite("UPDATE ON notification_outbox"))
		}
	case op == 26:
		s.elapse(time.Duration(10+s.r.IntN(30)) * time.Minute)
	case op >= 32 && op < 38:
		var match storeconfig.Silence
		switch op % 3 {
		case 0:
			match.RuleID = rule
		case 1:
			match.HostID = h.id
		default:
			if match.IncidentID = s.incident("status <> 'resolved'"); match.IncidentID == "" {
				match.RuleID = rule
			}
		}
		if s.broken == "" {
			s.silence(time.Duration(1+s.r.IntN(90))*time.Minute, match)
		}
	case op >= 38 && op < 41:
		if found := s.queueWorld.rows(s.db.Hostwatch, "SELECT id FROM silences WHERE ended_at IS NULL ORDER BY id"); len(found) > 0 && s.broken == "" {
			s.unmute(found[s.r.IntN(len(found))])
		}
	case op >= 41 && op < 44:
		s.elapse(time.Duration(1+s.r.IntN(90)) * time.Minute)
	case op >= 44 && op < 47 && s.broken == "":
		window := storeconfig.Window{Affects: []string{everyHost, `{"rules":"*","hosts":["` + h.id + `"]}`, `{"rules":["` + rule + `"],"hosts":"*"}`}[s.r.IntN(3)]}
		from, length := s.clock.Now().Add(time.Duration(s.r.IntN(30))*time.Minute), 1+s.r.IntN(90)
		if op == 44 {
			window.Kind, window.Weekdays, window.StartTime, window.Minutes = "weekly", 127, from.UTC().Format("15:04"), int64(length)
		} else {
			window.Kind, window.StartsAt, window.EndsAt = "once", from.Unix(), from.Add(time.Duration(length)*time.Minute).Unix()
		}
		s.plan(window)
	case op == 47 && s.broken == "":
		if found := s.queueWorld.rows(s.db.Hostwatch, "SELECT id FROM maintenance_windows ORDER BY id"); len(found) > 0 {
			id := found[s.r.IntN(len(found))]
			s.config([]string{"DELETE FROM maintenance_windows WHERE id = ?", "UPDATE maintenance_windows SET enabled = 1 - enabled WHERE id = ?"}[s.r.IntN(2)], id)
		}
	case op >= 50 && op < 53:
		at := s.local()
		s.config("UPDATE hub_settings SET quiet_enabled = ?, quiet_start = ?, quiet_end = ?, digest_time = ?", s.r.IntN(4) > 0,
			at.Add(time.Duration(s.r.IntN(120)-60)*time.Minute).Format("15:04"), at.Add(time.Duration(s.r.IntN(600))*time.Minute).Format("15:04"),
			at.Add(time.Duration(s.r.IntN(600))*time.Minute).Format("15:04"))
	case op >= 53:
		s.elapse(time.Duration(1+s.r.IntN(3)) * time.Hour)
	case op >= 48:
		s.config("UPDATE hub_settings SET timezone = ?", []string{"UTC", "Asia/Jakarta"}[s.r.IntN(2)])
	default:
		s.elapse([]time.Duration{lawStep, time.Minute, 2 * time.Minute, 4 * time.Minute, 6 * time.Minute}[s.r.IntN(5)])
	}
}

func lawAnswers(s *law, channel string) func(string) (int, string) {
	topic, status := s.topics[channel], []int{500, 0, 404, 429}[s.r.IntN(4)]
	return func(to string) (int, string) {
		if to == topic {
			return status, "60"
		}
		return 200, ""
	}
}

func (s *law) local() time.Time {
	if s.scalar(s.db.Hostwatch, "SELECT timezone FROM hub_settings") == "Asia/Jakarta" {
		return s.clock.Now().UTC().Add(7 * time.Hour)
	}
	return s.clock.Now().UTC()
}

func (s *law) digestsAtNight() bool {
	f := strings.Split(s.scalar(s.db.Hostwatch, "SELECT digest_time || '|' || quiet_start || '|' || quiet_end FROM hub_settings"), "|")
	if f[1] > f[2] {
		return f[0] >= f[1] || f[0] < f[2]
	}
	return f[0] >= f[1] && f[0] < f[2]
}

func (s *law) quiet() bool {
	f := strings.Split(s.scalar(s.db.Hostwatch, "SELECT quiet_enabled || '|' || quiet_start || '|' || quiet_end FROM hub_settings"), "|")
	at := s.local().Format("15:04")
	if f[1] > f[2] {
		return f[0] == "1" && (at >= f[1] || at < f[2])
	}
	return f[0] == "1" && at >= f[1] && at < f[2]
}

func (s *law) planned(incident string) bool {
	now := s.clock.Now()
	f := strings.Split(s.scalar(s.db.Hostwatch, "SELECT i.rule_id || '|' || coalesce(i.host_id, '-') || '|' || h.timezone FROM incidents i, hub_settings h WHERE i.id = ?", incident), "|")
	local := now.UTC()
	if f[2] == "Asia/Jakarta" {
		local = local.Add(7 * time.Hour)
	}
	for _, line := range s.queueWorld.rows(s.db.Hostwatch, `SELECT kind || '|' || coalesce(starts_at, 0) || '|' || coalesce(ends_at, 0) || '|' ||
		coalesce(start_time, '') || '|' || coalesce(duration_minutes, 0) || '|' || affects_json FROM maintenance_windows WHERE enabled ORDER BY id`) {
		w := strings.SplitN(line, "|", 6)
		if strings.Contains(w[5], `"rules":[`) && !strings.Contains(w[5], f[0]) || strings.Contains(w[5], `"hosts":[`) && !strings.Contains(w[5], f[1]) {
			continue
		}
		if w[0] == "once" {
			from, _ := strconv.ParseInt(w[1], 10, 64)
			to, _ := strconv.ParseInt(w[2], 10, 64)
			if from <= now.Unix() && now.Unix() < to {
				return true
			}
			continue
		}
		hour, _ := strconv.Atoi(w[3][:2])
		minute, _ := strconv.Atoi(w[3][3:])
		length, _ := strconv.Atoi(w[4])
		since := (local.Hour()*3600 + local.Minute()*60 + local.Second() - hour*3600 - minute*60 + 86400) % 86400
		if since < length*60 {
			return true
		}
	}
	return false
}

func (s *law) covered(incident string) bool {
	now := s.clock.Now().Unix()
	if s.planned(incident) {
		return true
	}
	return s.scalar(s.db.Hostwatch, `SELECT count(*) FROM silences q, incidents i WHERE i.id = ?1
		AND (q.rule_id IS NULL OR q.rule_id = i.rule_id) AND (q.host_id IS NULL OR q.host_id = i.host_id)
		AND (q.incident_id IS NULL OR q.incident_id = i.id) AND q.ended_at IS NULL AND q.ends_at > ?2`,
		incident, now) != "0"
}

func (s *law) judgeMutes() {
	s.d.Dispatch(s.ctx)
	for _, id := range s.queueWorld.rows(s.db.Hostwatch, "SELECT id FROM incidents WHERE held_since IS NOT NULL AND urgency <> 'log' ORDER BY id") {
		if status, _, urgency, _, _, _ := s.fact(id); urgency != "log" && !s.covered(id) {
			s.fail("S2 S6: %s incident %s is still held after its last mute ended", status, id)
		}
	}
	for key, n := range s.ended {
		_, incident, _ := strings.Cut(key, " ")
		released := s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incident_events WHERE incident_id = ? AND type = 'muted'", incident)
		if of, _ := strconv.Atoi(released); n > of+s.crashes {
			s.fail("S2: %d mute messages of %s for %d mutes", n, key, of)
		}
	}
}

func (s *law) heardAgain() {
	s.net.answers(nil)
	s.d.Firing = func(string) bool { return true }
	s.config("UPDATE notification_channels SET enabled = 1")
	if s.r.IntN(2) == 0 {
		s.config("UPDATE alert_rules SET remind_every_seconds = 86400 WHERE remind_every_seconds > 0")
	}
	owed := func() []string {
		return s.queueWorld.rows(s.db.Hostwatch, `SELECT i.id FROM incidents i JOIN alert_rules r ON r.id = i.rule_id
			WHERE i.status = 'open' AND i.urgency <> 'log' AND r.urgency <> 'log' AND r.remind_every_seconds > 0 AND EXISTS
				(SELECT 1 FROM alert_rule_channels a WHERE a.rule_id = r.id) ORDER BY i.id`)
	}
	if s.r.IntN(2) == 0 {
		at := s.local()
		s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = ?, quiet_end = ?, digest_time = ?",
			at.Add(time.Duration(s.r.IntN(1440))*time.Minute).Format("15:04"), at.Add(time.Duration(s.r.IntN(1440))*time.Minute).Format("15:04"),
			at.Add(time.Duration(s.r.IntN(1440))*time.Minute).Format("15:04"))
	}
	heard := 0
	for step := range 60 * 60 {
		if step == 12*60 {
			heard = len(s.net.received())
		}
		s.clock.Advance(time.Minute)
		s.d.Dispatch(s.ctx)
		s.step()
	}
	said := s.net.received()[heard:]
	for _, incident := range owed() {
		if !slices.ContainsFunc(said, func(p pushed) bool {
			return strings.Contains(p.body, incident) || strings.Contains(p.body, "more not shown")
		}) {
			s.fail("S2: nothing was said about %s for two days: %v", incident, s.queueWorld.rows(s.db.Hostwatch,
				"SELECT status || ' next ' || coalesce(next_repeat_at, '-') || ' held ' || coalesce(held_since, '-') || ' now ' || ? FROM incidents WHERE id = ?",
				s.clock.Now().Unix(), incident))
		}
	}
}

func (s *law) once(to, incident, as string) {
	if status, _, _, _, _, _ := s.fact(incident); status == "resolved" {
		return
	}
	mutes := s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incident_events WHERE incident_id = ? AND type = 'muted'", incident)
	if mutes == "0" {
		return
	}
	key := to + " " + incident + " " + mutes
	if before, said := s.afterMute[key]; said && before != as && s.crashes == 0 {
		s.fail("S2: %s was said to %s both as a %s and as a %s after one mute", incident, to, before, as)
	}
	s.afterMute[key] = as
}

func (s *law) release() {
	owed := s.queueWorld.rows(s.db.Hostwatch, `SELECT i.id || '|' || a.channel_id || '|' || i.held_since FROM incidents i
		JOIN alert_rules r ON r.id = i.rule_id JOIN alert_rule_channels a ON a.rule_id = r.id JOIN notification_channels c ON c.id = a.channel_id
		WHERE i.held_since IS NOT NULL AND i.status = 'open' AND i.urgency <> 'log' AND r.urgency <> 'log' AND c.enabled`)
	decided := map[string]bool{}
	for _, line := range owed {
		f := strings.Split(line, "|")
		decided[f[0]] = s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND held_since = ?", f[0], f[2]) != "0"
	}
	held := s.queueWorld.rows(s.db.Metrics, "SELECT id FROM notification_outbox WHERE state = 'held'")
	s.d.Dispatch(s.ctx)
	if s.quiet() && !s.digestsAtNight() {
		for _, id := range held {
			if s.scalar(s.db.Metrics, "SELECT state = 'pending' AND hold_until IS NOT NULL FROM notification_outbox WHERE id = ?", id) == "1" {
				s.fail("S4: the digest left in quiet hours with row %s", id)
			}
		}
	}
	if !s.quiet() && s.broken == "" {
		for _, row := range s.queueWorld.rows(s.db.Metrics, "SELECT id || ' of ' || channel_id FROM notification_outbox WHERE state = 'held' AND created_at < ?",
			s.clock.Now().Add(-72*time.Hour).Unix()) {
			s.fail("S4: row %s has been held for three days", row)
		}
	}
	for _, line := range owed {
		f := strings.Split(line, "|")
		if !decided[f[0]] && s.scalar(s.db.Hostwatch, "SELECT coalesce(held_since, 0) FROM incidents WHERE id = ?", f[0]) != f[2] &&
			s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND channel_id = ? AND held_since = ?", f[0], f[1], f[2]) == "0" {
			s.fail("S2: %s was released without a message for %s", f[0], s.topics[f[1]])
		}
	}
}

func (s *law) judge() {
	for _, id := range s.queueWorld.rows(s.db.Metrics, "SELECT DISTINCT incident_id FROM notification_outbox WHERE last_error = ?", storeconfig.Acknowledged) {
		if !s.acked[id] {
			s.fail("A2: a message of %s was dropped as acknowledged and nobody did", id)
		}
	}
	for _, row := range s.queueWorld.rows(s.db.Metrics, `SELECT id || ' ' || state FROM notification_outbox
		WHERE state NOT IN ('sent', 'failed', 'dropped') AND created_at < ?`, s.clock.Now().Add(-10*time.Minute).Unix()) {
		s.fail("N1: row %s never ended", row)
	}
	for _, id := range s.queueWorld.rows(s.db.Hostwatch, `SELECT i.id FROM incidents i JOIN alert_rules r ON r.id = i.rule_id
		WHERE i.status = 'open' AND i.urgency <> 'log' AND r.urgency <> 'log' AND i.reopened_count = 0
		AND NOT EXISTS (SELECT 1 FROM incident_events e WHERE e.incident_id = i.id AND e.text = 'No channel to notify')`) {
		if s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND kind IN ('firing', 'mute_expired')", id) == "0" &&
			s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incidents WHERE id = ? AND held_since IS NOT NULL", id) == "0" {
			s.fail("D1: an open incident was never queued: %s", id)
		}
	}
	for _, id := range s.queueWorld.rows(s.db.Hostwatch, `SELECT i.id FROM incidents i JOIN alert_rules r ON r.id = i.rule_id
		WHERE i.status = 'open' AND i.urgency <> 'log' AND r.urgency <> 'log' AND r.remind_every_seconds > 0 AND i.next_repeat_at IS NULL
		AND i.held_since IS NULL`) {
		s.fail("D3: no reminder is scheduled for %s", id)
	}
	for _, pair := range s.queueWorld.rows(s.db.Hostwatch, `SELECT i.id || '|' || a.channel_id FROM incidents i
		JOIN alert_rules r ON r.id = i.rule_id JOIN alert_rule_channels a ON a.rule_id = r.id JOIN notification_channels c ON c.id = a.channel_id
		WHERE i.status = 'resolved' AND i.resolve_reason = 'recovered' AND r.notify_on_clear AND r.urgency <> 'log' AND c.enabled
		AND i.resolved_at > ?`, s.clock.Now().Add(-20*time.Hour).Unix()) {
		incident, channel, _ := strings.Cut(pair, "|")
		var last pushed
		for _, p := range s.net.received() {
			if p.to == s.topics[channel] && p.status == 200 && strings.Contains(p.body, incident) {
				last = p
			}
		}
		given := s.scalar(s.db.Metrics, `SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND channel_id = ?
			AND kind = 'resolved' AND state IN ('dropped', 'failed')`, incident, channel)
		if last.to != "" && !strings.HasPrefix(last.title, "Recovered: ") && !digested(last.title) && given == "0" && !s.summed(last.to) && s.crashes == 0 {
			s.fail("D4: %s heard %q of %s and never that it recovered", last.to, last.title, incident)
		}
	}
}

func TestFR_ALERT_06_D7_AHubThatWasOffRemindsOfNothingThatEndedMeanwhile(t *testing.T) {
	t.Parallel()
	s := newLaw(t, newQueueWorld(t), 1)
	s.elapse(3 * time.Minute)
	disk, host, check := s.hosts[1], s.hosts[2], s.checks[1]
	disk.disk, host.up, check.failing = 99, false, true
	s.elapse(20 * time.Minute)
	if got := len(s.net.received()); got < 3 {
		t.Fatal(got)
	}
	s.clock.Advance(8 * time.Hour)
	before := len(s.net.received())
	disk.disk, host.up, check.failing = 20, true, false
	s.boot()
	s.elapse(20 * time.Minute)
	for _, p := range s.net.received()[before:] {
		if !strings.HasPrefix(p.title, "Recovered: ") {
			t.Error(p.at, p.title)
		}
	}
}

func TestL7_1_D1ToD8_TheDispatchLawsHoldOverRandomSequences(t *testing.T) {
	t.Parallel()
	dispatchLaws(t, false)
}

func TestL4_1_S1ToS6_TheMuteLawsHoldWithTheDispatchLawsOverRandomSequences(t *testing.T) {
	t.Parallel()
	dispatchLaws(t, true)
}

func dispatchLaws(t *testing.T, mutes bool) {
	sequences, moves, first := 3, 50, 0
	if mutes {
		sequences, moves, first = 1, 15, 3
	}
	if n, err := strconv.Atoi(os.Getenv("HW_LAW_SEQUENCES")); err == nil {
		sequences, moves = n, 50
	}
	if n, err := strconv.Atoi(os.Getenv("HW_LAW_SEED")); err == nil {
		first = n
	}
	dir, err := os.MkdirTemp("/dev/shm", "hw-l7-")
	if err != nil {
		dir = t.TempDir()
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	base := openQueueWorld(t, dir)
	sent, opened, mentions := 0, 0, 0
	for seed := first; seed < first+sequences; seed++ {
		s := newLaw(t, base, uint64(seed))
		s.mutes = mutes
		s.elapse(2 * time.Minute)
		for range moves {
			s.move()
			s.tick()
			if len(s.violations) > 0 {
				break
			}
		}
		s.heal()
		s.net.answers(nil)
		s.clock.jump(-s.clock.shift)
		s.elapse(90 * time.Minute)
		if mutes {
			s.config("UPDATE hub_settings SET quiet_enabled = 0")
			s.clock.Advance(24 * time.Hour)
			s.elapse(90 * time.Minute)
		}
		if len(s.violations) == 0 {
			s.judge()
			s.judgeMutes()
		}
		if mutes && len(s.violations) == 0 {
			s.heardAgain()
		}
		if t.Failed() || len(s.violations) > 0 {
			t.Fatalf("seed %d:\n%s", seed, strings.Join(s.violations[:min(len(s.violations), 8)], "\n"))
		}
		sent += len(s.net.received())
		mentions += s.mentions
		count, _ := strconv.Atoi(s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incidents"))
		opened += count
	}
	if sent < sequences || opened < sequences {
		t.Fatalf("the sequences exercised nothing: %d incidents, %d messages", opened, sent)
	}
	t.Logf("%d sequences, %d incidents, %d messages, %d alerts named within 300 s of their last message", sequences, opened, sent, mentions)
}

func digested(title string) bool {
	return strings.Contains(title, "attention") || strings.Contains(title, " acknowledged") || strings.Contains(title, " overnight alert") || strings.HasPrefix(title, "Closed: ") || strings.HasSuffix(title, " closed")
}
