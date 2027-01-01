package alert

import (
	"cmp"
	"context"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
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

const (
	mountKey   = "|mount:"
	goneAfter  = 10 * time.Minute
	notAlerted = "hostwatch does not alert about disks opened from the file manager."
)

var urgencies = []string{"wake", "today", "log"}

func rank(urgency string) int { return slices.Index(urgencies, urgency) }

type subject struct {
	kind, id, mount string
	host            *readmodel.EngineHost
	check           *readmodel.EngineCheck
	disk            *proto.Disk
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

const s3Copy = "s3"

func (s subject) key(rule string) string {
	switch {
	case s.kind == "hub" && s.id == s3Copy:
		return rule + "|hub|copy:" + s3Copy
	case s.kind == "hub":
		return rule + "|hub"
	case s.mount != "":
		return rule + "|" + s.kind + ":" + s.id + mountKey + s.mount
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
			if v.S3On {
				out = append(out, subject{kind: "hub", id: s3Copy})
			}
		}
	case *CheckFailingParams, *CertExpiryParams:
		for i := range v.Checks {
			if c := &v.Checks[i]; !c.Paused && (r.Kind != string(CertExpiry) || c.HTTPS) {
				out = append(out, subject{kind: "check", id: c.ID, host: hosts[c.HostID], check: c})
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

func perDisk(r Rule) bool { return seriesOf(r).key == "disk" }

func (e *Engine) eachDisk(r Rule, p *pass, hosts []subject) (out []subject) {
	for _, s := range hosts {
		mounts, off := map[string]*proto.Disk{}, false
		watched := func(mount string) bool {
			unwatched := p.view.Unwatched[s.id+mountKey+mount]
			off = off || unwatched
			return !unwatched && !proto.FromFileManager(mount)
		}
		if s.host.Latest != nil {
			for _, d := range e.hosts[s.id].disks {
				if watched(d.Mount) {
					mounts[d.Mount] = &d
				}
			}
		}
		for _, mount := range p.mounts[s.key(r.ID)] {
			if mounts[mount] == nil && watched(mount) {
				mounts[mount] = nil
			}
		}
		if len(mounts) == 0 && !off {
			out = append(out, s)
		}
		for _, mount := range slices.Sorted(maps.Keys(mounts)) {
			one := s
			one.mount, one.disk = mount, mounts[mount]
			if one.disk != nil {
				host, latest, used := *s.host, *s.host.Latest, storemetrics.UsedPct(one.disk)
				latest.DiskUsedPct, host.Latest = &used, &latest
				one.host = &host
			}
			out = append(out, one)
		}
	}
	return out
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
	whole, mount, _ := strings.Cut(i.Key, mountKey)
	if proto.FromFileManager(mount) {
		return notAlerted
	}
	if v.Unwatched[strings.TrimPrefix(whole, r.ID+"|host:")+mountKey+mount] {
		return "Alerts are off for this disk."
	}
	if r.Kind == string(MetricThreshold) && seriesOf(r).key != i.Metric {
		return "The alert rule now watches another metric."
	}
	if slices.ContainsFunc(subjects(r, v), func(s subject) bool { return s.key(r.ID) == whole }) {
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
		return "Copying to S3 is switched off."
	}
	return "The " + i.SubjectType + " is outside the scope of the alert rule."
}

func lastBackup(v readmodel.EngineView, wall time.Time) int64 {
	if v.LastBackupAt > wall.Unix()+3600 {
		return 0
	}
	return v.LastBackupAt
}

func offlineAfter(r Rule, h *readmodel.EngineHost) time.Duration {
	return max(time.Duration(r.ForSeconds)*time.Second, 3*time.Duration(h.IntervalSeconds)*time.Second, graceFloor)
}

func waits(r Rule, s subject) time.Duration {
	holdFor, _ := periods(r)
	switch params := r.Params.(type) {
	case *HostOfflineParams:
		return offlineAfter(r, s.host)
	case *CheckFailingParams:
		return holdFor + time.Duration(params.FailCount*s.check.IntervalSeconds)*time.Second
	}
	return holdFor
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

func (e *Engine) why(p *pass, s subject) string {
	switch {
	case s.check != nil || s.host == nil:
	case slices.ContainsFunc(p.offline[s.host.ID], unresolved):
		return "offline"
	case !e.online(s.host, p.now) || s.mount != "" && s.disk == nil:
		return "not_reporting"
	}
	return "no_value"
}

func unresolved(i *readmodel.EngineIncident) bool { return i.Status != "resolved" }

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

func (e *Engine) silence(p *pass, h *readmodel.EngineHost, since, limit time.Duration) (quiet, allowed time.Duration, excused bool) {
	address, err := netip.ParseAddr(h.Address)
	if e.Silent == nil || err != nil || !netguard.Beyond(address) {
		return p.now - since, limit, false
	}
	lost, down, wait := e.Silent(address, since)
	if lost > 0 {
		limit += reconnectTime
	}
	return p.now - since - lost, limit, down || wait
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
		quiet, limit, excused := e.silence(p, s.host, since, offlineAfter(r, s.host))
		switch {
		case quiet >= limit:
			if excused {
				return between, nil
			}
			m.reports = 0
			return breach, nil
		case m.reports >= params.RecoverSamples:
			return calm, nil
		}
		return between, nil
	case *MetricThresholdParams:
		if !e.online(s.host, p.now) || params.Metric == "disk" && s.disk == nil || s.host.Latest == nil || params.value(s.host.Latest) == nil {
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
		fill, known := e.fills(s.id)[s.mount]
		if !e.online(s.host, p.now) || s.disk == nil || !known {
			return noData, nil
		}
		fill.read(s.disk)
		m.fill = fill
		return params.judge(fill, m.raised), &m.fill.UsedPct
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
		since, good := p.view.S3Since, p.view.S3Fresh
		if s.id != s3Copy {
			last := lastBackup(p.view, p.wall)
			since, good = cmp.Or(last, p.view.HubCreatedAt), last > 0
		}
		switch {
		case p.wall.Unix()-since > int64(params.MaxAgeHours)*3600:
			return breach, nil
		case good:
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
	judged := subjects(r, p.view)
	if r.Urgency != "log" {
		for _, s := range judged {
			p.longest = max(p.longest, waits(r, s))
		}
	}
	if perDisk(r) {
		judged = e.eachDisk(r, p, slices.DeleteFunc(judged, func(s subject) bool { return !p.includes(s.id, false) }))
	}
	for _, s := range judged {
		p.covered[s.key(r.ID)] = seriesOf(r).key
		if _, offline := r.Params.(*HostOfflineParams); offline && !eligible(p.view, s.host) || !p.includes(s.hostID(), s.check != nil) {
			continue
		}
		if s.mount != "" && s.disk == nil && !p.active(s.key(r.ID)) {
			delete(e.pairs, pairKey{r.ID, s.id, s.mount})
			continue
		}
		if err := e.judgePair(p, r, s); err != nil {
			e.failed(p.ctx, "alert not judged", err, "rule_id", r.ID, "subject", s.id)
		}
	}
}

func (e *Engine) judgePair(p *pass, r Rule, s subject) (err error) {
	key, dedup := pairKey{r.ID, s.id, s.mount}, s.key(r.ID)
	var active, latched, holder *readmodel.EngineIncident
	held := false
	for _, o := range p.byKey[dedup] {
		switch {
		case r.Kind == string(MetricThreshold) && o.Metric != seriesOf(r).key:
		case o.Status == "resolved":
			latched = o
		default:
			active = o
		}
	}
	for _, o := range p.offline[s.hostID()] {
		if r.Kind != string(HostOffline) && rank(o.Urgency) <= rank(r.Urgency) {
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
	m.raised = active != nil || latched != nil
	v, observed := e.verdict(p, r, s, &m, active)
	if v == breach && !m.breach.on {
		m.breachEval = e.eval
	}
	m.breach.mark(v == breach, p.now)
	m.calm.mark(v == calm, p.now)
	m.judged = p.now
	if active != nil {
		e.judged(active.ID, e.confirms(p, r, s, v), p.wall)
		if s.mount != "" {
			if err := e.restate(p, key, s, &m, *active); err != nil {
				return err
			}
		}
	}
	holdFor, recoverFor := periods(r)
	heard := !awaits || online && e.hosts[s.host.ID].eval > m.breachEval
	idle := v == breach && active == nil && latched == nil
	due := idle && m.breach.lasted(p.now, holdFor)
	m.pending, m.noData = idle && !held && (!due || !heard), v == noData
	m.name, m.why = s.name(), ""
	m.due, m.timed = m.breach.from+holdFor, !due && (!awaits || online)
	if m.noData {
		m.why = e.why(p, s)
	}
	switch {
	case v == calm:
		if latched != nil {
			err = e.write(p.ctx, key, func(tx *sqlitex.Tx) error { return storeconfig.ClearLatch(p.ctx, tx, dedup) })
		}
		if err == nil && active != nil && m.calm.lasted(p.now, recoverFor) {
			reopened := p.view.Reopened[active.ID]
			since := cmp.Or(reopened, active.Began, active.OpenedAt)
			lasted := clock.Short(p.wall.Sub(time.Unix(since, 0)))
			said := "Recovered. The alert was open for " + lasted
			if reopened == 0 && active.Began > 0 {
				said = "Recovered after " + lasted
			}
			if r.Kind == string(DiskForecast) {
				said, err = e.eased(p, s, m.fill.UsedPct)
			}
			if err != nil {
				return err
			}
			err = e.close(p, key, active.ID, "recovered", "recovered", said)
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

func (p *pass) active(key string) bool {
	return slices.ContainsFunc(p.byKey[key], unresolved)
}

func (e *Engine) restate(p *pass, key pairKey, s subject, m *pair, i readmodel.EngineIncident) error {
	m.gone.mark(s.disk == nil && s.host.Latest != nil && e.online(s.host, p.now), p.now)
	gone := strings.HasSuffix(i.Lede, storeconfig.RemovedOnPurpose)
	lede, line := "", diskCalled(s.mount)+" on "+s.name()
	switch {
	case s.disk != nil && gone:
		line += " is reported again."
	case !gone && m.gone.lasted(p.now, goneAfter):
		line += " is no longer reported."
		lede = line
		if fill, known := e.fills(s.id)[s.mount]; known {
			lede += " It was " + rounded(fill.UsedPct) + " used at the last report."
		}
		lede += " " + storeconfig.RemovedOnPurpose
	default:
		return nil
	}
	var restated bool
	err := e.write(p.ctx, key, func(tx *sqlitex.Tx) (err error) {
		restated, err = storeconfig.RestateDisk(p.ctx, tx, i.ID, lede, line, p.wall)
		return err
	})
	if err == nil && restated {
		e.send("incident.changed", IncidentChanged{i.ID, "updated", i.Status, i.Severity, &i.HostID, nil})
	}
	return err
}

func (e *Engine) eased(p *pass, s subject, used float64) (string, error) {
	said := "It is " + rounded(used) + " used and no longer filling up."
	var open string
	err := e.db.Hostwatch.Reader.Do(p.ctx, func(tx *sqlitex.Tx) (err error) {
		open, err = storeconfig.OpenAlmostFull(p.ctx, tx, s.id, s.mount)
		return err
	})
	if open != "" {
		said += " " + open + " is still open for it."
	}
	return said, err
}
