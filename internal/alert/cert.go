package alert

import "time"

const yearShownBeyond = 300 * 24 * time.Hour

func certTitle(notAfter *int64, daysLeft int, now time.Time, zone *time.Location) (suffix string, expired bool) {
	if notAfter == nil {
		if daysLeft < 0 {
			return " certificate has expired", true
		}
		return " certificate expires soon", false
	}
	at := time.Unix(*notAfter, 0).In(zone)
	verb, layout := " certificate expires ", "2 Jan"
	if expired = now.After(at); expired {
		verb = " certificate expired "
	}
	if at.Sub(now).Abs() > yearShownBeyond {
		layout += " 2006"
	}
	return verb + at.Format(layout), expired
}
