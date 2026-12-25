package config

import (
	"database/sql"
	"errors"
	"time"
)

var ErrNotFound = errors.New("not found")

func missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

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

func affected(res sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
