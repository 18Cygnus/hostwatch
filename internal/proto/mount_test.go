package proto_test

import (
	"testing"

	"github.com/18cygnus/hostwatch/internal/proto"
)

func TestFR_METRIC_08_ARY118_ADiskOpenedFromTheFileManagerIsKnownByItsPath(t *testing.T) {
	for mount, want := range map[string]bool{
		"/run/media/arya/WININSTALL": true, "/media/arya/USB stick": true, "/media/arya/..": true,
		"/": false, "/media": false, "/media/usb": false, "/run/media/arya": false, "/media/arya/": false, "/media//x": false,
		"/media/arya/deep/er": false, "/run/media/arya/disk/sub": false, "/mnt/arya/disk": false, "/srv/media/arya/disk": false,
		"/mediaserver/a/b": false, "/run/mediax/a/b": false, "media/a/b": false,
	} {
		if got := proto.FromFileManager(mount); got != want {
			t.Errorf("FromFileManager(%q) = %v", mount, got)
		}
	}
}
