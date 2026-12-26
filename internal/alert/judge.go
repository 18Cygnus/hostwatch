package alert

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type verdict int

const (
	noData verdict = iota
	between
	breach
	calm
)

var urgencies = []string{"wake", "today", "log"}

func rank(urgency string) int { return slices.Index(urgencies, urgency) }

type subject struct {
	kind, id string
	host     *readmodel.EngineHost
	check    *readmodel.EngineCheck
}

func (s subject) hostID() string {
	switch {
	case s.check != nil:
		return s.check.HostID
	case s.host != nil:
		return s.host.ID
	}
	return ""
}

func (s subject) checkID() string {
	if s.check == nil {
		return ""
	}
	return s.check.ID
}

func (s subject) key(rule string) string {
	if s.kind == "hub" {
		return rule + "|hub"
	}
	return rule + "|" + s.kind + ":" + s.id
}

func (s subject) name() string {
	switch {
	case s.check != nil:
		return s.check.Name
	case s.host != nil:
		return s.host.Name
	}
	return "Hub"
}

func covers(r Rule, s subject) bool {
	switch r.ScopeType {
	case "all", "hub":
		return true
	case "host":
		return s.hostID() == r.ScopeID
	case "group":
		return s.check != nil && s.check.GroupID == r.ScopeID || s.check == nil && s.host.GroupID == r.ScopeID
	}
	return s.checkID() == r.ScopeID
}

func subjects(r Rule, v readmodel.EngineView) (out []subject) {
	hosts := map[string]*readmodel.EngineHost{}
	for i := range v.Hosts {
		hosts[v.Hosts[i].ID] = &v.Hosts[i]
	}
	if r.Kind == string(HostOffline) && r.IgnoreNoData {
		return nil
	}
	switch p := r.Params.(type) {
	case *BackupStaleParams:
		if p.BackupsEnabled {
			out = []subject{{kind: "hub", id: "hub"}}
		}
	case *CheckFailingParams, *CertExpiryParams:
		for i := range v.Checks {
			if c := &v.Checks[i]; !c.Paused && (r.Kind != string(CertExpiry) || c.HTTPS) {
				out = append(out, subject{"check", c.ID, hosts[c.HostID], c})
			}
		}
	default:
		for i := range v.Hosts {
			if h := &v.Hosts[i]; !h.Paused {
				out = append(out, subject{kind: "host", id: h.ID, host: h})
			}
		}
	}
	return slices.DeleteFunc(out, func(s subject) bool { return !covers(r, s) })
}

func Unjudged(ctx context.Context, tx *sqlitex.Tx, i storeconfig.Incident) (why string, err error) {
	var rules []Rule
	if i.RuleID != "" {
		if rules, err = Rules(ctx, tx, i.RuleID); err != nil {
			return "", err
		}
	}
	view, err := readmodel.ReadSubjects(ctx, tx, i.HostID, i.CheckID)
	return unjudged(rules, view, i), err
}

func unjudged(rules []Rule, v readmodel.EngineView, i storeconfig.Incident) string {
	host, check := i.SubjectType == "host", i.SubjectType == "check"
	switch {
	case host && len(v.Hosts) == 0 || check && len(v.Checks) == 0:
		return "The " + i.SubjectType + " was deleted."
	case len(rules) == 0:
		return "The alert rule was deleted."
	case !rules[0].Enabled:
		return "The alert rule is switched off."
	case rules[0].Params == nil:
		return "The alert rule is broken and is not evaluated."
	case host && v.Hosts[0].Paused || check && v.Checks[0].Paused:
		return "The " + i.SubjectType + " is paused."
	}
	r := rules[0]
	if r.Kind == string(MetricThreshold) && seriesOf(r).key != i.Metric {
		return "The alert rule now watches another metric."
	}
	if slices.ContainsFunc(subjects(r, v), func(s subject) bool { return s.key(r.ID) == i.Key }) {
		return ""
	}
	switch p := r.Params.(type) {
	case *HostOfflineParams:
		if r.IgnoreNoData {
			return "The alert rule ignores missing data, so it never reports a host as offline."
		}
	case *CertExpiryParams:
		if !v.Checks[0].HTTPS {
			return "The check does not use HTTPS, so it has no certificate to watch."
		}
	case *BackupStaleParams:
		if !p.BackupsEnabled {
			return "Backups are switched off."
		}
	}
	return "The " + i.SubjectType + " is outside the scope of the alert rule."
}

func lastBackup(v readmodel.EngineView, wall time.Time) int64 {
	if v.LastBackupAt > wall.Unix()+3600 {
		return 0
	}
	return v.LastBackupAt
}

func staleBackups(v readmodel.EngineView, wall time.Time, hours int) (local, remote bool) {
	old := func(since int64) bool { return wall.Unix()-since > int64(hours)*3600 }
	return old(cmp.Or(lastBackup(v, wall), v.HubCreatedAt)), v.S3On && old(v.S3Since)
}

func aboutS3SwitchedOff(v readmodel.EngineView, dedup string) bool {
	return !v.S3On && slices.ContainsFunc(v.Incidents, func(i readmodel.EngineIncident) bool {
		return i.Key == dedup && i.Status != "resolved" && i.Metric == s3Series.key
	})
}

func offlineAfter(r Rule, h *readmodel.EngineHost) time.Duration {
	return max(time.Duration(r.ForSeconds)*time.Second, 3*time.Duration(h.IntervalSeconds)*time.Second, graceFloor)
}

func eligible(v readmodel.EngineView, h *readmodel.EngineHost) bool {
	return h.Seen || h.CreatedAt < v.RestoredAt || slices.ContainsFunc(v.Incidents, func(i readmodel.EngineIncident) bool {
		return i.Kind == string(HostOffline) && i.HostID == h.ID && i.Status != "resolved"
	})
}

func (e *Engine) online(h *readmodel.EngineHost, now time.Duration) bool {
	m := e.hosts[h.ID]
	return m.eval > 0 && now-m.at <= 3*time.Duration(h.IntervalSeconds)*time.Second
}

func (e *Engine) awaitsHost(p *pass, r Rule, s subject) bool {
	if r.Kind != string(CheckFailing) || s.host == nil || s.host.Paused || !eligible(p.view, s.host) {
		return false
	}
	return slices.ContainsFunc(p.rules, func(o Rule) bool {
		return o.Kind == string(HostOffline) && o.Enabled && o.Params != nil && !o.IgnoreNoData && rank(o.Urgency) <= rank(r.Urgency) &&
			offlineAfter(o, s.host) <= maxAwaited && covers(o, subject{kind: "host", id: s.host.ID, host: s.host})
	})
}

func periods(r Rule) (holdFor, recoverFor time.Duration) {
	holdFor = time.Duration(r.ForSeconds) * time.Second
	switch p := r.Params.(type) {
	case *HostOfflineParams:
		holdFor = 0
	case *DiskForecastParams:
		recoverFor = max(holdFor, forecastCalm)
	case *HostRebootedParams:
		holdFor, recoverFor = 0, time.Duration(p.AutoResolveSeconds)*time.Second
	case *MetricThresholdParams:
		recoverFor = time.Duration(p.RecoverForSeconds) * time.Second
	}
	return holdFor, recoverFor
}

func (e *Engine) verdict(p *pass, r Rule, s subject, m *pair, active *readmodel.EngineIncident) (verdict, *float64) {
	switch params := r.Params.(type) {
	case *HostOfflineParams:
		h := e.hosts[s.id]
		if !m.baselined && h.eval != e.eval {
			m.countedEval = h.eval
		}
		m.baselined = true
		if h.eval != m.countedEval {
			if e.before-max(m.countedAt, e.graceEnd, h.resumed) >= offlineAfter(r, s.host) {
				m.reports = 0
			}
			m.reports, m.countedEval, m.countedAt = m.reports+1, h.eval, h.at
		}
		since := max(e.graceEnd, h.resumed)
		if h.eval > 0 {
			since = max(since, h.at)
		}
		switch {
		case p.now-since >= offlineAfter(r, s.host):
			m.reports = 0
			return breach, nil
		case m.reports >= params.RecoverSamples:
			return calm, nil
		}
		return between, nil
	case *MetricThresholdParams:
		if !e.online(s.host, p.now) || s.host.Latest == nil || params.value(s.host.Latest) == nil {
			return noData, nil
		}
		value, high := params.Breach(s.host.Latest)
		if high {
			return breach, &value
		}
		if _, safe := params.Cleared(s.host.Latest); safe {
			return calm, &value
		}
		return between, &value
	case *DiskForecastParams:
		if !e.online(s.host, p.now) {
			return noData, nil
		}
		held := ""
		if active != nil {
			held = strings.TrimPrefix(active.Note, mountNote)
		}
		v, fill := params.judge(e.fills(s.id), held)
		m.fill = fill
		return v, &fill.UsedPct
	case *CheckFailingParams:
		switch {
		case !s.check.Ran:
			return noData, nil
		case s.check.Failures-m.failBase >= params.FailCount:
			value := float64(s.check.Failures - m.failBase)
			return breach, &value
		case s.check.Successes-m.passBase >= params.RecoverCount:
			return calm, nil
		}
		return between, nil
	case *CertExpiryParams:
		if s.check.CertDays == nil {
			return noData, nil
		}
		value := float64(*s.check.CertDays)
		switch {
		case *s.check.CertDays < params.DaysLeft:
			return breach, &value
		case *s.check.CertDays > params.DaysLeft:
			return calm, &value
		}
		return between, &value
	case *HostRebootedParams:
		switch {
		case active != nil:
			return calm, nil
		case !e.online(s.host, p.now) || s.host.Latest == nil || s.host.Latest.UptimeSeconds == nil:
			return noData, nil
		}
		uptime := *s.host.Latest.UptimeSeconds
		boot := s.host.Latest.SampledAt.Unix() - uptime
		if opened, reported := p.view.Reboots[s.key(r.ID)]; uptime >= int64(params.UptimeBelowSeconds) || !s.host.Rebooted || reported && opened >= boot {
			return calm, nil
		}
		value := float64(uptime)
		return breach, &value
	case *BackupStaleParams:
		local, remote := staleBackups(p.view, p.wall, params.MaxAgeHours)
		switch {
		case local || remote:
			return breach, nil
		case lastBackup(p.view, p.wall) > 0 && (!p.view.S3On || p.view.S3Fresh):
			return calm, nil
		}
		return between, nil
	}
	return noData, nil
}

const noPing = "icmp_not_permitted"

func (e *Engine) confirms(p *pass, r Rule, s subject, v verdict) bool {
	switch {
	case p.now < e.graceEnd:
		return false
	case s.check != nil && s.check.Error == noPing:
		return v != calm
	case s.check != nil && s.check.RanAt < e.startWall.Unix():
		return false
	case r.Kind == string(HostOffline):
		return v == breach
	case r.Kind == string(HostRebooted):
		return true
	case r.Kind == string(DiskForecast) && v == noData:
		return p.now-e.startAt >= 2*forecastPoints*time.Minute
	case r.Kind == string(CheckFailing):
		return v != calm && s.check.Failures > 0
	}
	return v != calm
}

func (e *Engine) judgeRule(p *pass, r Rule) {
	if !r.Enabled {
		return
	}
	if r.Params == nil {
		for _, i := range p.view.Incidents {
			if i.RuleID == r.ID && i.Status != "resolved" {
				e.judged(i.ID, p.now >= e.graceEnd, p.wall)
			}
		}
		return
	}
	for _, s := range subjects(r, p.view) {
		if aboutS3SwitchedOff(p.view, s.key(r.ID)) {
			continue
		}
		p.covered[s.key(r.ID)] = seriesOf(r).key
		if _, offline := r.Params.(*HostOfflineParams); offline && !eligible(p.view, s.host) || !p.includes(s.hostID(), s.check != nil) {
			continue
		}
		if err := e.judgePair(p, r, s); err != nil {
			e.failed(p.ctx, "alert not judged", err, "rule_id", r.ID, "subject", s.id)
		}
	}
}

func (e *Engine) judgePair(p *pass, r Rule, s subject) (err error) {
	key, dedup := pairKey{r.ID, s.id}, s.key(r.ID)
	var active, latched, holder *readmodel.EngineIncident
	held := false
	for i := range p.view.Incidents {
		o := &p.view.Incidents[i]
		switch {
		case o.Key == dedup && (r.Kind != string(MetricThreshold) || o.Metric == seriesOf(r).key):
			if o.Status == "resolved" {
				latched = o
			} else {
				active = o
			}
		case r.Kind != string(HostOffline) && o.Kind == string(HostOffline) && o.HostID != "" && o.HostID == s.hostID() && rank(o.Urgency) <= rank(r.Urgency):
			held = true
			if o.Status != "resolved" && holder == nil {
				holder = o
			}
		}
	}
	m := e.pairs[key]
	if p.now-m.judged > pairGap || m.held && !held {
		m = pair{}
	}
	m.held = held
	awaits := e.awaitsHost(p, r, s)
	online := s.host != nil && e.online(s.host, p.now)
	switch {
	case held:
		m.awaitingHost = false
	case awaits && !online:
		m.awaitingHost = true
	case m.awaitingHost:
		m = pair{}
	}
	if c := s.check; c != nil {
		if !m.baselined {
			m.failBase, m.passBase, m.baselined = c.Failures, c.Successes, true
		}
		if c.Failures < m.failBase {
			m.failBase = 0
		}
		if c.Successes < m.passBase {
			m.passBase = 0
		}
	}
	m.dedup, m.host, m.check = dedup, s.hostID(), s.check != nil
	v, observed := e.verdict(p, r, s, &m, active)
	if v == breach && !m.breach.on {
		m.breachEval = e.eval
	}
	m.breach.mark(v == breach, p.now)
	m.calm.mark(v == calm, p.now)
	m.judged = p.now
	if active != nil {
		e.judged(active.ID, e.confirms(p, r, s, v), p.wall)
	}
	holdFor, recoverFor := periods(r)
	heard := !awaits || online && e.hosts[s.host.ID].eval > m.breachEval
	idle := v == breach && active == nil && latched == nil
	due := idle && m.breach.lasted(p.now, holdFor)
	m.pending, m.noData = idle && !held && (!due || !heard), v == noData
	switch {
	case v == calm:
		if latched != nil {
			err = e.write(p.ctx, key, func(tx *sqlitex.Tx) error { return storeconfig.ClearLatch(p.ctx, tx, dedup) })
		}
		if err == nil && active != nil && m.calm.lasted(p.now, recoverFor) {
			since := cmp.Or(p.view.Reopened[active.ID], active.OpenedAt)
			err = e.close(p, key, active.ID, "recovered", "recovered",
				"Recovered after "+shortDuration(p.wall.Sub(time.Unix(since, 0))))
		}
	case due && holder != nil:
		if !p.view.Held[readmodel.Held{IncidentID: holder.ID, RuleID: r.ID, HostID: s.hostID(), CheckID: s.checkID()}] {
			err = e.holdBack(p, key, *holder, alarm(p, r, s, observed, m.fill))
		}
	case due && !held && heard:
		err = e.open(p, key, alarm(p, r, s, observed, m.fill))
	case active != nil && r.Kind == string(CertExpiry):
		err = e.redate(p, key, s.check.CertNotAfter, r.Params.(*CertExpiryParams).DaysLeft, *active)
	}
	if err == nil {
		e.pairs[key] = m
	}
	return err
}

func (e *Engine) open(p *pass, key pairKey, a storeconfig.Alarm) error {
	var incident storeconfig.IncidentRef
	var opened bool
	err := e.write(p.ctx, key, func(tx *sqlitex.Tx) (err error) {
		if incident, opened, err = storeconfig.OpenIncident(p.ctx, tx, a); err == nil && opened {
			err = holdOpened(p.ctx, tx, a.At, incident.ID)
		}
		return err
	})
	if err == nil && opened {
		e.opened(p.ctx, incident)
	}
	return err
}

func (e *Engine) holdBack(p *pass, key pairKey, holder readmodel.EngineIncident, a storeconfig.Alarm) error {
	var added bool
	err := e.write(p.ctx, key, func(tx *sqlitex.Tx) (err error) {
		added, err = storeconfig.HoldBack(p.ctx, tx, holder.ID, a)
		return err
	})
	if err == nil && added {
		e.send("incident.changed", IncidentChanged{holder.ID, "updated", holder.Status, holder.Severity, &holder.HostID, nil})
	}
	return err
}
