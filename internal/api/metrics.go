package api

import (
	"cmp"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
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

var errNoHost = errors.New("api: no such host")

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
	var host readmodel.HostState
	var found bool
	id := r.PathValue("host_id")
	if err := t.db.Hostwatch.Reader.Do(r.Context(), func(tx *sqlitex.Tx) (err error) {
		host, found, err = readmodel.ReadHost(r.Context(), tx, id)
		return err
	}); err != nil {
		return nil, err
	}
	if !found {
		return nil, errNoHost
	}
	now, step := t.clock.Now(), span.length/span.points
	from, buckets := window(now, step, span.points, cmp.Or(span.delay, int64(host.IntervalSeconds)))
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
			s.Expected = step / int64(host.IntervalSeconds)
		}
		view.Series = append(view.Series, s)
	}
	if since := readmodel.HealthAt(now, host).OfflineSince; since != 0 && read["samples"].Avg[span.points-1] == nil {
		view.NoDataSince = optionalTime(time.Unix(since, 0))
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
	var hosts []string
	if err := t.db.Hostwatch.Reader.Do(r.Context(), func(tx *sqlitex.Tx) (err error) {
		hosts, err = readmodel.ScopedHosts(r.Context(), tx, q.Get("group_id"), listParam(r, "host_id"))
		return err
	}); err != nil {
		return nil, err
	}
	view.StepSeconds = (span.length + view.Points - 1) / view.Points
	from, buckets := window(t.clock.Now(), view.StepSeconds, view.Points, cmp.Or(span.delay, sparklineDelay))
	view.From, view.To = buckets[0], time.Unix(from+view.Points*view.StepSeconds, 0).UTC()
	return view, t.db.Metrics.Reader.Do(r.Context(), func(tx *sqlitex.Tx) error {
		for _, id := range hosts {
			read, err := readmodel.ReadSeries(r.Context(), tx, span.source, []string{view.Metric}, id, from, view.StepSeconds, int(view.Points))
			if err != nil {
				return err
			}
			view.Hosts[id] = read[view.Metric].Avg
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
	var fleet []readmodel.FleetHost
	if err := t.db.Hostwatch.Reader.Do(r.Context(), func(tx *sqlitex.Tx) (err error) {
		fleet, err = readmodel.ReadFleet(r.Context(), tx, r.URL.Query().Get("group_id"), listParam(r, "tag_id"))
		return err
	}); err != nil {
		return nil, err
	}
	var view summaryView
	counts := map[readmodel.Status]*int{readmodel.StatusOK: &view.Healthy, readmodel.StatusWarn: &view.Warning,
		readmodel.StatusCrit: &view.Down, readmodel.StatusPending: &view.Pending, readmodel.StatusPaused: &view.Paused}
	now, cpu, measured := t.clock.Now(), 0.0, 0
	for _, host := range fleet {
		health := readmodel.HealthAt(now, host.State)
		*counts[health.Status]++
		if host.State.Paused || health.Presence != readmodel.Online {
			continue
		}
		view.Egress += host.NetTx.V
		if host.CPU.Valid {
			cpu, measured = cpu+host.CPU.V, measured+1
		}
	}
	view.Total = len(fleet) - view.Paused
	if measured > 0 {
		avg := cpu / float64(measured)
		view.AvgCPU = &avg
	}
	return view, nil
}
