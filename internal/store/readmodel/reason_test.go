package readmodel

import (
	"maps"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestFR_INC_01_ACheckIncidentUsesTheWordsOfTheUptimeScreen(t *testing.T) {
	screen, err := os.ReadFile("../../../web/static/js/29-uptime-hub.js")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)const CHECK_ERRORS = \{(.*?)\n\};`).FindStringSubmatch(string(screen))
	if block == nil || !strings.Contains(string(screen), "?? 'it failed'") {
		t.Fatal("the sentences of the screen were not found")
	}
	said := map[string]string{}
	for _, entry := range regexp.MustCompile(`(\w+): \['[^']*', '([^']*)'\]`).FindAllStringSubmatch(block[1], -1) {
		said[entry[1]] = entry[2]
	}
	if !maps.Equal(said, reasons) {
		t.Fatal(said, reasons)
	}
	for code, want := range map[string]string{"status 503": "unexpected status 503", "status 0": "unexpected status", "new_code 200": "it failed"} {
		name, status, _ := strings.Cut(code, " ")
		number, _ := strconv.Atoi(status)
		if got := Reason(name, number); got != want {
			t.Error(code, got)
		}
	}
}
