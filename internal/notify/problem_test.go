package notify

import (
	"encoding/json/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/netguard"
)

type problem struct {
	Error string `json:"error"`
	Said  string `json:"said"`
}

func problems(t *testing.T) (out []problem) {
	t.Helper()
	data, err := os.ReadFile("testdata/send-problems.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func stored(machine string) *netguard.Error {
	code, status, _ := strings.Cut(machine, " ")
	n, _ := strconv.Atoi(strings.Trim(status, "()"))
	return &netguard.Error{Code: netguard.Code(code), Status: n}
}

func TestFR_NOTIF_09_EveryDeliveryErrorIsSaidAsASentence(t *testing.T) {
	table := problems(t)
	for _, p := range table {
		failure := stored(p.Error)
		if failure.Error() != p.Error {
			t.Fatalf("the table says %q, netguard stores %q", p.Error, failure.Error())
		}
		if got := explain(failure); got != p.Said {
			t.Errorf("%s: %q, want %q", p.Error, got, p.Said)
		}
	}
	source, err := os.ReadFile("../netguard/netguard.go")
	if err != nil {
		t.Fatal(err)
	}
	codes := regexp.MustCompile(`Code = "(\w+)"`).FindAllStringSubmatch(string(source), -1)
	if len(codes) < 8 {
		t.Fatalf("found only %d netguard codes", len(codes))
	}
	for _, m := range codes {
		if !slices.ContainsFunc(table, func(p problem) bool { return string(stored(p.Error).Code) == m[1] }) {
			t.Errorf("netguard code %s has no sentence in the table", m[1])
		}
	}
}

func TestFR_NOTIF_04_ATimelineLineSaysWhatFailedAndWhatHappensNext(t *testing.T) {
	for want, c := range map[string]struct {
		kind          Event
		channel, code string
		retry         string
	}{
		"Alert to phone failed: the service is getting too many messages (HTTP 429). Trying again in 1m 30s.": {Firing, "phone", "http_4xx (429)", "1m 30s"},
		"Reminder to Discord failed: the service refused it (HTTP 404). Gave up.":                             {Repeat, "Discord", "http_4xx (404)", ""},
		"Recovery to phone failed: no answer within 10 seconds. Trying again in 30s.":                         {Resolved, "phone", "timeout", "30s"},
		"Mute ended message to phone failed: could not connect. Gave up.":                                     {MuteExpired, "phone", "connect_failed", ""},
		"Notification to phone failed: the server name was not found. Gave up.":                               {Event("heartbeat"), "phone", "dns_failed", ""},
	} {
		if got := failureLine(c.kind, c.channel, c.code, stored(c.code), c.retry); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
	const want = "Alert to phone failed: the message cannot be read. Gave up."
	if got := failureLine(Firing, "phone", "the message cannot be read", nil, ""); got != want {
		t.Errorf("a reason the hub wrote as a sentence became %q, want %q", got, want)
	}
}
