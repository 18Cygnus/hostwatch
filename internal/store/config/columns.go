package config

import (
	"errors"
	"time"
)

var ErrNotFound = errors.New("not found")

type unixTime struct{ t *time.Time }

func (u unixTime) Scan(src any) error {
	if v, ok := src.(int64); ok {
		*u.t = time.Unix(v, 0).UTC()
	}
	return nil
}

func seconds(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Unix()
}
