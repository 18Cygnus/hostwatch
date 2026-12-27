package api

import (
	"cmp"
	"context"
	"encoding/base64"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	uptime "github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/netguard"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	day            = 24 * time.Hour
	historyDays    = 90
	recentResults  = 20
	runsPerTarget  = 5
	runEvery       = time.Minute / runsPerTarget
	sparklinePoint = 40
)

var (
	uptimeRanges = map[string]time.Duration{"24h": day, "7d": 7 * day, "90d": historyDays * day}
	seriesSteps  = map[string]struct{ step, points int64 }{"6h": {300, 72}, "24h": {900, 96}}
)

type checksAPI struct {
	inventory
	scheduler *uptime.Scheduler
	guard     *netguard.Guard
	publish   func(string, any)
	perTarget *httpx.Limiter
}

func CheckHandlers(db *sqlitex.DB, s *uptime.Scheduler, guard *netguard.Guard, publish func(string, any), engine *alert.Engine, c clock.Clock, log *slog.Logger) map[string]http.Handler {
	v := checksAPI{inventory{db: db, engine: engine, clock: c, log: log}, s, guard, publish, httpx.NewLimiter(c, runEvery, runsPerTarget, limiterSize)}
	return jsonHandlers(log, map[string]func(http.ResponseWriter, *http.Request) error{
		"listChecks":         v.list,
		"createCheck":        v.create,
		"getCheck":           v.get,
		"updateCheck":        v.update,
		"deleteCheck":        v.delete,
		"runCheckNow":        v.run,
		"listCheckResults":   v.results,
		"getCheckSeries":     asJSON(v.checkSeries),
		"getCheckSparklines": asJSON(v.checkSparklines),
		"getChecksSummary":   asJSON(v.checkSummary),
	})
}

type uptimeStats struct {
	Pct24h *float64 `json:"pct_24h"`
	Pct7d  *float64 `json:"pct_7d"`
	Pct90d *float64 `json:"pct_90d"`
}

type checkView struct {
	ID              string                    `json:"id"`
	Name            string                    `json:"name"`
	Type            string                    `json:"type"`
	Target          string                    `json:"target"`
	Host            *readmodel.HostRef        `json:"host"`
	RemovedHostName *string                   `json:"removed_host_name"`
	Group           readmodel.Group           `json:"group"`
	IntervalSeconds int                       `json:"interval_seconds"`
	TimeoutSeconds  int                       `json:"timeout_seconds"`
	Retries         int                       `json:"retries"`
	HTTPMethod      *string                   `json:"http_method"`
	ExpectedStatus  *string                   `json:"expected_status"`
	Keyword         *string                   `json:"keyword"`
	MaxRedirects    *int                      `json:"max_redirects"`
	VerifyTLS       bool                      `json:"verify_tls"`
	SlowMS          *int                      `json:"slow_ms"`
	AutoCreated     bool                      `json:"auto_created"`
	Status          readmodel.Status          `json:"status"`
	ConfigError     *string                   `json:"config_error"`
	Paused          bool                      `json:"paused"`
	PausedAt        *time.Time                `json:"paused_at"`
	StateSince      *time.Time                `json:"state_since"`
	LastCheckedAt   *time.Time                `json:"last_checked_at"`
	LastResult      *storemetrics.CheckResult `json:"last_result"`
	Uptime          uptimeStats               `json:"uptime"`
	TLSDaysLeft     *int                      `json:"tls_days_left"`
	CreatedAt       time.Time                 `json:"created_at"`
	History         []dayState                `json:"history_90d,omitzero"`
}

func viewCheck(c storeconfig.Check, s storemetrics.CheckState) checkView {
	out := checkView{ID: c.ID, Name: c.Name, Type: c.Type, Target: c.Target, RemovedHostName: optional(c.RemovedHostName),
		Group: readmodel.Group{ID: c.GroupID, Name: c.GroupName}, IntervalSeconds: c.IntervalSeconds,
		TimeoutSeconds: c.TimeoutSeconds, Retries: c.Retries, VerifyTLS: c.VerifyTLS, SlowMS: c.SlowMS, AutoCreated: c.AutoCreated,
		Status: uptime.StatusOf(c.PausedAt != nil, s.State), Paused: c.PausedAt != nil, PausedAt: readmodel.UnixTime(c.PausedAt),
		StateSince: readmodel.UnixTime(&s.Since), LastCheckedAt: readmodel.UnixTime(s.LastResultAt), TLSDaysLeft: s.TLSDaysLeft,
		CreatedAt: utc(c.CreatedAt)}
	if c.HostID != "" {
		out.Host = &readmodel.HostRef{ID: c.HostID, Name: c.HostName}
	}
	if c.Type == string(uptime.HTTP) {
		out.HTTPMethod, out.ExpectedStatus, out.Keyword, out.MaxRedirects = &c.Method, &c.ExpectedStatus, optional(c.Keyword), &c.MaxRedirects
	}
	if s.LastError == string(uptime.ICMPNotPermitted) || s.LastError == string(uptime.HubOffline) {
		out.ConfigError = &s.LastError
	}
	return out
}

func (v checksAPI) views(ctx context.Context, id string) ([]checkView, error) {
	var checks []storeconfig.Check
	if err := v.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		checks, err = storeconfig.Checks(ctx, tx, id)
		return err
	}); err != nil {
		return nil, err
	}
	var states map[string]storemetrics.CheckState
	if err := v.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		states, err = storemetrics.CheckStates(ctx, tx, id)
		return err
	}); err != nil {
		return nil, err
	}
	out := make([]checkView, len(checks))
	for i, c := range checks {
		out[i] = viewCheck(c, states[c.ID])
	}
	return out, nil
}

func (v checksAPI) view(ctx context.Context, id string) (checkView, error) {
	views, err := v.views(ctx, id)
	if err == nil && (id == "" || len(views) == 0) {
		err = storeconfig.ErrNotFound
	}
	if err != nil {
		return checkView{}, err
	}
	return views[0], v.complete(ctx, views[:1], nil)
}

func wholeHour(t time.Time) int64 { return t.Unix() / 3600 * 3600 }

func percent(r storemetrics.Runs) *float64 {
	if r.Counted == 0 {
		return nil
	}
	p := float64(r.OK*10000/r.Counted) / 100
	return &p
}

func (v checksAPI) newest(ctx context.Context, tx *sqlitex.Tx, id string, limit int) ([]storemetrics.CheckResult, error) {
	return storemetrics.Results(ctx, tx, id, storemetrics.ResultFilter{Before: v.clock.Now().Unix() + 1, Limit: limit})
}

func (v checksAPI) hubZone(ctx context.Context) (*time.Location, error) {
	settings, err := storeconfig.ReadRetention(ctx, v.db.Hostwatch.Reader)
	if err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		zone = time.UTC
	}
	return zone, nil
}

func (v checksAPI) bar(ctx context.Context, tx *sqlitex.Tx, c checkView, zone *time.Location) ([]dayState, error) {
	now := v.clock.Now()
	today, first := noon(now, zone), noon(c.CreatedAt, zone)
	if oldest := today.AddDate(0, 0, 1-historyDays); first.Before(oldest) {
		first = oldest
	}
	hours, err := storemetrics.CheckHours(ctx, tx, c.ID, wholeHour(first.Add(-day/2)), now.Unix())
	return history(hours, first, today), err
}

func (v checksAPI) complete(ctx context.Context, views []checkView, bars *time.Location) error {
	now := v.clock.Now()
	since := [3]int64{wholeHour(now.Add(-uptimeRanges["24h"])), wholeHour(now.Add(-uptimeRanges["7d"])), wholeHour(now.Add(-uptimeRanges["90d"]))}
	return v.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		for i := range views {
			last, err := v.newest(ctx, tx, views[i].ID, 1)
			if err != nil {
				return err
			}
			if len(last) > 0 {
				views[i].LastResult = &last[0]
			}
			runs, err := storemetrics.Uptime(ctx, tx, views[i].ID, now.Unix(), since)
			if err != nil {
				return err
			}
			views[i].Uptime = uptimeStats{percent(runs[0]), percent(runs[1]), percent(runs[2])}
			if bars != nil {
				if views[i].History, err = v.bar(ctx, tx, views[i], bars); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (v checksAPI) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	group, host, kind, state := q.Get("group_id"), q.Get("host_id"), q.Get("type"), q.Get("state")
	needle, include := strings.ToLower(q.Get("q")), q.Get("include")
	if group != "" && !ids.Valid(ids.Group, group) || host != "" && !ids.Valid(ids.Host, host) ||
		!slices.Contains([]string{"", "http", "tcp", "icmp"}, kind) || !slices.Contains([]string{"", "all", "failing", "paused"}, state) ||
		!slices.Contains([]string{"", "history_90d"}, include) {
		return errBody
	}
	views, err := v.views(r.Context(), "")
	if err != nil {
		return err
	}
	views = slices.DeleteFunc(views, func(c checkView) bool {
		return group != "" && c.Group.ID != group || host != "" && (c.Host == nil || c.Host.ID != host) ||
			kind != "" && c.Type != kind || state == "failing" && c.Status != readmodel.StatusCrit || state == "paused" && !c.Paused ||
			!strings.Contains(strings.ToLower(c.Name), needle) && !strings.Contains(strings.ToLower(c.Target), needle)
	})
	page, err := paginate(r, views, func(c checkView) string { return strings.ToLower(c.Name) + "\x00" + c.ID })
	if err != nil {
		return err
	}
	var bars *time.Location
	if include != "" {
		if bars, err = v.hubZone(r.Context()); err != nil {
			return err
		}
	}
	if err := v.complete(r.Context(), page.Items, bars); err != nil {
		return err
	}
	return respond(w, http.StatusOK, page)
}

type dayState struct {
	Day   string `json:"day"`
	State string `json:"state"`
}

func history(hours []storemetrics.CheckHour, first, today time.Time) []dayState {
	counted, failed := map[string]int{}, map[string]int{}
	for _, h := range hours {
		on := time.Unix(h.TS, 0).In(today.Location()).Format(time.DateOnly)
		counted[on], failed[on] = counted[on]+h.OK+h.Fail, failed[on]+h.Fail
	}
	out := []dayState{}
	for d := first; !d.After(today); d = d.AddDate(0, 0, 1) {
		on := d.Format(time.DateOnly)
		state := "down"
		switch {
		case counted[on] == 0:
			state = "no_data"
		case failed[on] == 0:
			state = "ok"
		case failed[on]*20 < counted[on]:
			state = "partial"
		}
		out = append(out, dayState{on, state})
	}
	return out
}

func noon(t time.Time, zone *time.Location) time.Time {
	y, m, d := t.In(zone).Date()
	return time.Date(y, m, d, 12, 0, 0, 0, zone)
}

func (v checksAPI) get(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("check_id")
	view, err := v.view(ctx, id)
	if err != nil {
		return err
	}
	zone, err := v.hubZone(ctx)
	if err != nil {
		return err
	}
	var bar []dayState
	var recent []storemetrics.CheckResult
	if err := v.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if bar, err = v.bar(ctx, tx, view, zone); err != nil {
			return err
		}
		recent, err = v.newest(ctx, tx, id, recentResults)
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, struct {
		Check   checkView                  `json:"check"`
		History []dayState                 `json:"history_90d"`
		Recent  []storemetrics.CheckResult `json:"recent_results"`
	}{view, bar, recent})
}

func (v checksAPI) results(w http.ResponseWriter, r *http.Request) error {
	ctx, id, q := r.Context(), r.PathValue("check_id"), r.URL.Query()
	limit, err := pageLimit(r)
	if err != nil {
		return err
	}
	filter := storemetrics.ResultFilter{Limit: limit + 1}
	for name, into := range map[string]*int64{"from": &filter.From, "to": &filter.Before} {
		if raw := q.Get(name); raw != "" {
			at, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return errBody
			}
			*into = max(at.Unix(), 1)
		}
	}
	if raw := q.Get("cursor"); raw != "" {
		data, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			return errBody
		}
		before, err := strconv.ParseInt(string(data), 10, 64)
		if err != nil || before < 1 {
			return errBody
		}
		filter.Before = min(before, cmp.Or(filter.Before, before))
	}
	ahead := v.clock.Now().Unix() + 1
	filter.Before = min(ahead, cmp.Or(filter.Before, ahead))
	if q.Has("ok") {
		passed, err := strconv.ParseBool(q.Get("ok"))
		if err != nil {
			return errBody
		}
		filter.OK = &passed
	}
	if _, err := storeconfig.CheckByID(ctx, v.db.Hostwatch.Reader, id); err != nil {
		return err
	}
	var out listPage[storemetrics.CheckResult]
	if err := v.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		out.Items, err = storemetrics.Results(ctx, tx, id, filter)
		return err
	}); err != nil {
		return err
	}
	if len(out.Items) > limit {
		out.Items = out.Items[:limit]
		next := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(out.Items[limit-1].TS.Unix(), 10)))
		out.NextCursor = &next
	}
	return respond(w, http.StatusOK, out)
}

type probeSeries struct {
	Probe string     `json:"probe"`
	Avg   []*float64 `json:"avg_ms"`
	Max   []*float64 `json:"max_ms"`
}

type checkSeriesView struct {
	CheckID     string        `json:"check_id"`
	Range       string        `json:"range"`
	From        time.Time     `json:"from"`
	To          time.Time     `json:"to"`
	StepSeconds int64         `json:"step_seconds"`
	Buckets     []time.Time   `json:"buckets"`
	Probes      []probeSeries `json:"probes"`
	DownSince   *time.Time    `json:"down_since"`
}

func (v checksAPI) checkSeries(r *http.Request) (any, error) {
	name := cmp.Or(r.URL.Query().Get("range"), "6h")
	span, ok := seriesSteps[name]
	if !ok {
		return nil, badQuery("range must be 6h or 24h.")
	}
	ctx, id := r.Context(), r.PathValue("check_id")
	view, err := v.view(ctx, id)
	if err != nil {
		return nil, err
	}
	from, buckets := window(v.clock.Now(), span.step, span.points, 0)
	out := checkSeriesView{CheckID: id, Range: name, From: buckets[0], To: utc(from + span.step*span.points), StepSeconds: span.step,
		Buckets: buckets}
	if view.Status == readmodel.StatusCrit {
		out.DownSince = view.StateSince
	}
	return out, v.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		avg, most, err := storemetrics.CheckLatencies(ctx, tx, id, from, span.step, int(span.points))
		out.Probes = []probeSeries{{"hub", avg, most}}
		return err
	})
}

type checkSparklines struct {
	From        time.Time             `json:"from"`
	To          time.Time             `json:"to"`
	Points      int64                 `json:"points"`
	StepSeconds int64                 `json:"step_seconds"`
	Checks      map[string][]*float64 `json:"checks"`
}

func groupScope(r *http.Request) (string, error) {
	group := r.URL.Query().Get("group_id")
	if group != "" && !ids.Valid(ids.Group, group) {
		return "", badQuery("group_id must be a group id.")
	}
	return group, nil
}

func (v checksAPI) checkSparklines(r *http.Request) (any, error) {
	points := int64(sparklinePoint)
	if q := r.URL.Query(); q.Has("points") {
		n, err := strconv.ParseInt(q.Get("points"), 10, 64)
		if err != nil || n < 10 || n > 120 {
			return nil, badQuery("points must be 10 to 120.")
		}
		points = n
	}
	group, err := groupScope(r)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	views, err := v.views(ctx, "")
	if err != nil {
		return nil, err
	}
	step := (int64(day/time.Second) + points - 1) / points
	from, buckets := window(v.clock.Now(), step, points, 0)
	out := checkSparklines{From: buckets[0], To: utc(from + step*points), Points: points, StepSeconds: step, Checks: map[string][]*float64{}}
	return out, v.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		for _, c := range views {
			if group != "" && c.Group.ID != group {
				continue
			}
			avg, _, err := storemetrics.CheckLatencies(ctx, tx, c.ID, from, step, int(points))
			if err != nil {
				return err
			}
			out.Checks[c.ID] = avg
		}
		return nil
	})
}

type checkSummaryView struct {
	Range      string   `json:"range"`
	Checks     int      `json:"checks"`
	UptimePct  *float64 `json:"uptime_pct"`
	ResponseMS *float64 `json:"median_response_ms"`
	FailingNow int      `json:"failing_now"`
	Incidents  int      `json:"incidents"`
}

func median(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	m := (values[(len(values)-1)/2] + values[len(values)/2]) / 2
	return &m
}

func (v checksAPI) checkSummary(r *http.Request) (any, error) {
	name := cmp.Or(r.URL.Query().Get("range"), "7d")
	length, ok := uptimeRanges[name]
	if !ok {
		return nil, badQuery("range must be 24h, 7d or 90d.")
	}
	group, err := groupScope(r)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	views, err := v.views(ctx, "")
	if err != nil {
		return nil, err
	}
	since := v.clock.Now().Add(-length)
	drawn := seriesSteps["24h"]
	from, _ := window(v.clock.Now(), drawn.step, drawn.points, 0)
	out := checkSummaryView{Range: name}
	var ups, responses []float64
	if err := v.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		for _, c := range views {
			if group != "" && c.Group.ID != group {
				continue
			}
			out.Checks++
			if c.Paused {
				continue
			}
			if c.Status == readmodel.StatusCrit {
				out.FailingNow++
			}
			hours, err := storemetrics.CheckHours(ctx, tx, c.ID, wholeHour(since), v.clock.Now().Unix())
			if err != nil {
				return err
			}
			passed, counted := 0, 0
			var latencies []float64
			for _, h := range hours {
				passed, counted = passed+h.OK, counted+h.OK+h.Fail
				if h.LatencyMS != nil {
					latencies = append(latencies, *h.LatencyMS)
				}
			}
			if counted > 0 {
				ups = append(ups, 100*float64(passed)/float64(counted))
			}
			if name == "24h" {
				avg, _, err := storemetrics.CheckLatencies(ctx, tx, c.ID, from, drawn.step, int(drawn.points))
				if err != nil {
					return err
				}
				latencies = latencies[:0]
				for _, a := range avg {
					if a != nil {
						latencies = append(latencies, *a)
					}
				}
			}
			if m := median(latencies); m != nil {
				responses = append(responses, *m)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(ups) > 0 {
		sum := 0.0
		for _, u := range ups {
			sum += u
		}
		mean := math.Floor(sum/float64(len(ups))*100+1e-9) / 100
		out.UptimePct = &mean
	}
	out.ResponseMS = median(responses)
	return out, v.read(r, func(tx *sqlitex.Tx) (err error) {
		out.Incidents, err = storeconfig.CountCheckIncidents(ctx, tx, group, since.Unix())
		return err
	})
}
