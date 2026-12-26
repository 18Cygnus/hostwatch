package clock

import "time"

func Wall(y int, m time.Month, d, hour, minute int, zone *time.Location) time.Time {
	naive := time.Date(y, m, d, hour, minute, 0, 0, time.UTC)
	var readings []time.Time
	for _, aside := range []time.Duration{-24 * time.Hour, 24 * time.Hour} {
		_, offset := naive.Add(aside).In(zone).Zone()
		readings = append(readings, naive.Add(-time.Duration(offset)*time.Second).In(zone))
	}
	for _, t := range readings {
		if t.Hour() == naive.Hour() && t.Minute() == naive.Minute() {
			return t
		}
	}
	return readings[0]
}
