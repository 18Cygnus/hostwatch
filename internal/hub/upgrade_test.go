package hub

import (
	"context"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_BACKUP_07_TheHubDoesNotAskToBeStarted(t *testing.T) {
	err := noUpgradeBackup(context.Background(), sqlitex.File{})
	if err == nil || strings.Contains(err.Error(), "start the hub") || !strings.Contains(err.Error(), "the version you had before") {
		t.Errorf("a hub that cannot upgrade says %v", err)
	}
}
