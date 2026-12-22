package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func PublicURL(ctx context.Context, r *sqlitex.Reader) (publicURL string, err error) {
	err = r.Do(ctx, func(tx *sqlitex.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT coalesce(public_url, '') FROM hub_settings").Scan(&publicURL)
	})
	return publicURL, err
}
