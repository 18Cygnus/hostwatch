package notify_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"maps"
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/18cygnus/hostwatch/internal/notify"
)

func TestFR_NOTIF_06_3_TheDocumentedExamplesAreWhatTheHubSends(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../docs/webhook.md")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[notify.Event]bool{}
	for _, example := range regexp.MustCompile("(?s)```json\n(.*?)\n```").FindAllSubmatch(doc, -1) {
		want := jsontext.Value(slices.Clone(example[1]))
		if err := want.Compact(); err != nil {
			t.Fatal(err, string(example[1]))
		}
		var m notify.Message
		if err := jsonv2.Unmarshal(want, &m, jsonv2.RejectUnknownMembers(true)); err != nil {
			t.Fatal(err, string(want))
		}
		r := receive(t, nil)
		if _, err := send(&notify.Webhook{URL: r.URL, Format: "json"}, m); err != nil {
			t.Fatal(err)
		}
		if got := r.only(t).body; got != string(want) {
			t.Errorf("%s:\n%s\nwant\n%s", m.Event, got, want)
		}
		seen[m.Event] = true
	}
	all := []notify.Event{notify.Digest, notify.Firing, notify.MuteExpired, notify.Repeat, notify.Resolved, notify.Test}
	if got := slices.Sorted(maps.Keys(seen)); !slices.Equal(got, all) {
		t.Error("events with an example:", got)
	}
}
