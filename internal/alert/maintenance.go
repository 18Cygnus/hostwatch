package alert

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

type Selection struct {
	All bool
	IDs []string
}

func (s Selection) MarshalJSONTo(e *jsontext.Encoder) error {
	if s.All {
		return e.WriteToken(jsontext.String("*"))
	}
	return json.MarshalEncode(e, append([]string{}, s.IDs...))
}

func (s *Selection) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	switch d.PeekKind() {
	case '"':
		var all string
		if err := json.UnmarshalDecode(d, &all); err != nil || all != "*" {
			return errors.Join(err, errors.New(`must be "*" or a list of ids`))
		}
		*s = Selection{All: true}
		return nil
	case '[':
		*s = Selection{}
		return json.UnmarshalDecode(d, &s.IDs)
	}
	return errors.New(`must be "*" or a list of ids`)
}

func (s Selection) has(id string) bool { return s.All || slices.Contains(s.IDs, id) }

type Affects struct {
	Rules  Selection `json:"rules"`
	Hosts  Selection `json:"hosts"`
	Groups []string  `json:"groups,omitempty"`
}

func (a Affects) place(hostID, groupID string) bool {
	return a.Hosts.has(hostID) || slices.Contains(a.Groups, groupID)
}

type Span struct{ From, To time.Time }

func (s Span) holds(at time.Time) bool { return !at.Before(s.From) && at.Before(s.To) }

func wallClock(y int, m time.Month, d, hour, minute int, zone *time.Location) time.Time {
	naive := time.Date(y, m, d, hour, minute, 0, 0, time.UTC)
	var readings []time.Time
	for _, aside := range []time.Duration{-24 * time.Hour, 24 * time.Hour} {
		_, offset := naive.Add(aside).In(zone).Zone()
		readings = append(readings, naive.Add(-time.Duration(offset)*time.Second).In(zone))
	}
	for _, t := range readings {
		if t.Hour() == hour && t.Minute() == minute {
			return t
		}
	}
	return readings[0]
}

func Runs(w storeconfig.Window, after time.Time, zone *time.Location, most int) []Span {
	if w.Kind == "once" {
		if s := (Span{time.Unix(w.StartsAt, 0), time.Unix(w.EndsAt, 0)}); s.To.After(after) {
			return []Span{s}
		}
		return nil
	}
	hours, minutes, _ := strings.Cut(w.StartTime, ":")
	hour, _ := strconv.Atoi(hours)
	minute, _ := strconv.Atoi(minutes)
	length := time.Duration(w.Minutes) * time.Minute
	y, m, d := after.Add(-length).In(zone).Date()
	var out []Span
	for day := d - 1; len(out) < most && day < d+1+7*(most+2); day++ {
		if weekday := time.Date(y, m, day, 12, 0, 0, 0, time.UTC).Weekday(); w.Weekdays&(1<<((int(weekday)+6)%7)) == 0 {
			continue
		}
		from := wallClock(y, m, day, hour, minute, zone)
		if s := (Span{from, from.Add(length)}); s.To.After(after) {
			out = append(out, s)
		}
	}
	return out
}

func runsBetween(w storeconfig.Window, since, until time.Time, zone *time.Location) (out []Span) {
	for _, s := range Runs(w, since, zone, 1+int(until.Sub(since)/(24*time.Hour))+int(w.Minutes/(24*60))+1) {
		if !s.From.After(until) {
			out = append(out, s)
		}
	}
	return out
}
