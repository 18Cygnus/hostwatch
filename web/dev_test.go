//go:build dev

package web

import (
	"bytes"
	"testing"
)

func TestFR_UI_01_DevBuildCarriesTheDemoData(t *testing.T) {
	for _, mark := range demoMarks {
		if !bytes.Contains(AppJS(), []byte(mark)) {
			t.Errorf("app.js of a dev build lacks %q", mark)
		}
	}
}
