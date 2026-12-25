package hub

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/netguard"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var newGuard = func(db *sqlitex.DB, o Options) *netguard.Guard {
	return netguard.New(func() bool {
		allowed, err := storeconfig.AllowPrivateTargets(context.Background(), db.Hostwatch.Reader)
		if err != nil {
			o.Log.Warn("private targets stay blocked, the setting was not read", "error", err)
		}
		return allowed && err == nil
	})
}
