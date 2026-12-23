package api

import (
	"cmp"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var spans = map[string]struct {
	length, points, delay int64
	source                readmodel.Source
}{
	"1h":  {3600, 60, 0, readmodel.Samples},
	"24h": {86400, 96, 125, readmodel.MinuteRollups},
	"7d":  {604800, 84, 3720, readmodel.HourRollups},
}

const sparklineDelay = 15

var units = map[string]string{
	"cpu_pct": "percent", "mem_used_pct": "percent", "mem_avail_pct": "percent", "disk_used_pct": "percent", "load1": "load",
	"net_rx_bps": "bytes_per_second", "net_tx_bps": "bytes_per_second", "disk_used_bytes": "bytes", "samples": "count",
}

type telemetry struct {
	db    *sqlitex.DB
	clock clock.Clock
	log   *slog.Logger
}

type badQuery string

func (b badQuery) Error() string { return string(b) }

const badScope = badQuery("group_id and tag_id must be group and tag ids.")

var errNoHost = errors.New("api: no such host")

func scope(q url.Values) (func(*readmodel.Host) bool, bool) {
	group := q.Get("group_id")
	var tags []string
	for _, raw := range q["tag_id"] {
		tags = append(tags, strings.Split(raw, ",")...)
	}
	valid := (group == "" || ids.Valid(ids.Group, group)) && !slices.ContainsFunc(tags, func(id string) bool { return !ids.Valid(ids.Tag, id) })
	return func(h *readmodel.Host) bool {
		if group != "" && h.Group.ID != group {
			return false
		}
		for _, id := range tags {
			if !slices.ContainsFunc(h.Tags, func(t readmodel.Tag) bool { return t.ID == id }) {
				return false
			}
		}
		return true
	}, valid
}

func MetricsHandlers(db *sqlitex.DB, c clock.Clock, log *slog.Logger) map[string]http.Handler {
	t := telemetry{db, c, log}
	out := map[string]http.Handler{}
	for id, fn := range map[string]func(*http.Request) (any, error){
		"getHostSeries":     t.series,
		"getHostSparklines": t.sparklines,
		"getHostsSummary":   t.summary,
	} {
		out[id] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := fn(r)
			var bad badQuery
			switch {
			case errors.As(err, &bad):
				httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusBadRequest, Code: "bad_request", Detail: string(bad)})
			case errors.Is(err, errNoHost):
				httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusNotFound, Code: "not_found"})
			case err != nil:
				logFailure(t.log, r, "request failed", err)
				httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusInternalServerError, Code: "internal"})
			default:
				if err := respond(w, http.StatusOK, body); err != nil {
					logFailure(t.log, r, "response not sent", err)
				}
			}
		})
	}
	return out
}

func listParam(r *http.Request, name string) (values []string) {
	for _, v := range strings.Split(strings.Join(r.URL.Query()[name], ","), ",") {
		if v != "" && !slices.Contains(values, v) {
			values = append(values, v)
		}
	}
	return values
}

func window(now time.Time, step, points, delay int64) (from int64, buckets []time.Time) {
	from = (now.Unix()-delay)/step*step + step - points*step
	for i := range points {
		buckets = append(buckets, time.Unix(from+i*step, 0).UTC())
	}
	return from, buckets
}

type metricSeries struct {
	Metric   string     `json:"metric"`
	Unit     string     `json:"unit"`
	Avg      []*float64 `json:"avg"`
	Max      []*float64 `json:"max"`
	Expected int64      `json:"expected_per_bucket,omitzero"`
}

type seriesView struct {
	HostID      string         `json:"host_id"`
	Range       string         `json:"range"`
	From        time.Time      `json:"from"`
	To          time.Time      `json:"to"`
	StepSeconds int64          `json:"step_seconds"`
	Points      int64          `json:"points"`
	Source      string         `json:"source"`
	Buckets     []time.Time    `json:"buckets"`
	Series      []metricSeries `json:"series"`
	NoDataSince *time.Time     `json:"no_data_since"`
}

func (t telemetry) series(r *http.Request) (any, error) {
	name := r.URL.Query().Get("range")
	span, ok := spans[name]
	if !ok {
		return nil, badQuery("range must be 1h, 24h or 7d.")
	}
	wanted := listParam(r, "metric")
	if len(wanted) == 0 || slices.ContainsFunc(wanted, func(m string) bool { return units[m] == "" }) {
		return nil, badQuery("metric must list one or more of " + strings.Join(slices.Sorted(maps.Keys(units)), ", ") + ".")
	}
	id := r.PathValue("host_id")
	hosts, err := t.hosts(r, id)
	if err != nil {
		return nil, err
	}
	if len(hosts) == 0 {
		return nil, errNoHost
	}
	host, step := hosts[0], span.length/span.points
	from, buckets := window(t.clock.Now(), step, span.points, cmp.Or(span.delay, host.Interval()))
	var read map[string]readmodel.Series
	columns := wanted
	if !slices.Contains(columns, "samples") {
		columns = append(slices.Clip(wanted), "samples")
	}
	if err := t.db.Metrics.Reader.Do(r.Context(), func(tx *sqlitex.Tx) (err error) {
		read, err = readmodel.ReadSeries(r.Context(), tx, span.source, columns, id, from, step, int(span.points))
		return err
	}); err != nil {
		return nil, err
	}
	view := seriesView{HostID: id, Range: name, From: buckets[0], To: time.Unix(from+span.length, 0).UTC(), StepSeconds: step,
		Points: span.points, Source: span.source.Name, Buckets: buckets}
	for _, m := range wanted {
		s := metricSeries{Metric: m, Unit: units[m], Avg: read[m].Avg, Max: read[m].Max}
		if m == "samples" {
			s.Expected = step / host.Interval()
		}
		view.Series = append(view.Series, s)
	}
	if read["samples"].Avg[span.points-1] == nil {
		view.NoDataSince = host.Presence.OfflineSince
	}
	return view, nil
}

type sparklineView struct {
	Metric      string                `json:"metric"`
	Range       string                `json:"range"`
	From        time.Time             `json:"from"`
	To          time.Time             `json:"to"`
	Points      int64                 `json:"points"`
	StepSeconds int64                 `json:"step_seconds"`
	Hosts       map[string][]*float64 `json:"hosts"`
}

func (t telemetry) sparklines(r *http.Request) (any, error) {
	q := r.URL.Query()
	view := sparklineView{Metric: "cpu_pct", Range: "24h", Points: 40, Hosts: map[string][]*float64{}}
	if q.Has("metric") {
		view.Metric = q.Get("metric")
	}
	if q.Has("range") {
		view.Range = q.Get("range")
	}
	span, ok := spans[view.Range]
	if !ok || units[view.Metric] == "" {
		return nil, badQuery("Unknown metric or range.")
	}
	if q.Has("points") {
		n, err := strconv.ParseInt(q.Get("points"), 10, 64)
		if err != nil || n < 10 || n > 120 {
			return nil, badQuery("points must be 10 to 120.")
		}
		view.Points = n
	}
	inScope, ok := scope(q)
	if !ok {
		return nil, badScope
	}
	hosts, err := t.hosts(r, "")
	if err != nil {
		return nil, err
	}
	only := listParam(r, "host_id")
	hosts = slices.DeleteFunc(hosts, func(h *readmodel.Host) bool { return !inScope(h) || len(only) > 0 && !slices.Contains(only, h.ID) })
	view.StepSeconds = (span.length + view.Points - 1) / view.Points
	from, buckets := window(t.clock.Now(), view.StepSeconds, view.Points, cmp.Or(span.delay, sparklineDelay))
	view.From, view.To = buckets[0], time.Unix(from+view.Points*view.StepSeconds, 0).UTC()
	return view, t.db.Metrics.Reader.Do(r.Context(), func(tx *sqlitex.Tx) error {
		for _, h := range hosts {
			read, err := readmodel.ReadSeries(r.Context(), tx, span.source, []string{view.Metric}, h.ID, from, view.StepSeconds, int(view.Points))
			if err != nil {
				return err
			}
			view.Hosts[h.ID] = read[view.Metric].Avg
		}
		return nil
	})
}

type summaryView struct {
	Total   int      `json:"total"`
	Healthy int      `json:"healthy"`
	Warning int      `json:"warning"`
	Down    int      `json:"down"`
	Pending int      `json:"pending"`
	Paused  int      `json:"paused"`
	AvgCPU  *float64 `json:"avg_cpu_pct"`
	Egress  float64  `json:"egress_bps"`
}

func (t telemetry) summary(r *http.Request) (any, error) {
	inScope, ok := scope(r.URL.Query())
	if !ok {
		return nil, badScope
	}
	hosts, err := t.hosts(r, "")
	if err != nil {
		return nil, err
	}
	var view summaryView
	counts := map[readmodel.Status]*int{readmodel.StatusOK: &view.Healthy, readmodel.StatusWarn: &view.Warning,
		readmodel.StatusCrit: &view.Down, readmodel.StatusPending: &view.Pending, readmodel.StatusPaused: &view.Paused}
	cpu, measured := 0.0, 0
	for _, h := range hosts {
		if !inScope(h) {
			continue
		}
		*counts[h.Status]++
		if h.Paused {
			continue
		}
		view.Total++
		if h.Latest == nil {
			continue
		}
		if h.Latest.NetTxBps != nil {
			view.Egress += float64(*h.Latest.NetTxBps)
		}
		if h.Latest.CPUPct != nil {
			cpu, measured = cpu+*h.Latest.CPUPct, measured+1
		}
	}
	if measured > 0 {
		avg := cpu / float64(measured)
		view.AvgCPU = &avg
	}
	return view, nil
}

func (t telemetry) hosts(r *http.Request, id string) (hosts []*readmodel.Host, err error) {
	err = t.db.Hostwatch.Reader.Do(r.Context(), func(tx *sqlitex.Tx) error {
		hosts, err = readmodel.Hosts(r.Context(), tx, id, t.clock.Now())
		return err
	})
	return hosts, err
}
