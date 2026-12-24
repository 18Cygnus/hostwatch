package hub

import (
	"context"
	"errors"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func noUpgradeBackup(context.Context, sqlitex.File) error {
	return errors.New("this version of hostwatch cannot make that backup: your data is unchanged, run the version you had before")
}
