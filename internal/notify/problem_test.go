package notify

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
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
		"Quiet hours digest to phone failed: the secure connection failed. Gave up.":                          {Digest, "phone", "tls_failed", ""},
		"Notification to phone failed: the server name could not be looked up. Gave up.":                      {Event("heartbeat"), "phone", "dns_failed", ""},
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

type leaking struct{ netguard bool }

func (l leaking) Do(r *http.Request, _ netguard.Options) (*http.Response, error) {
	err := error(&url.Error{Op: "Post", URL: r.URL.String(), Err: errors.New(r.Header.Get("Authorization"))})
	if l.netguard {
		err = errors.Join(&netguard.Error{Code: netguard.TLSFailed}, err)
	}
	return nil, err
}

func TestFR_NOTIF_05_NoSecretEntersADeliverySentence(t *testing.T) {
	const secret = "TESTSECRET"
	configs := map[string]Config{
		"ntfy":     &Ntfy{BaseURL: "https://ntfy.example.test", Topic: "topic-" + secret, AccessToken: "tk_" + secret},
		"telegram": &Telegram{BotToken: "123:" + secret, ChatID: "42"},
		"webhook": &Webhook{URL: "https://hooks.example.test/" + secret + "?key=" + secret, Format: "json",
			HeaderName: "Authorization", HeaderValue: secret},
		"blocked": &Webhook{URL: "https://127.0.0.1/" + secret, Format: "json"},
	}
	for name, config := range configs {
		config.Normalize()
		for said, client := range map[string]Client{
			"the message was not sent":     leaking{},
			"the secure connection failed": leaking{netguard: true},
		} {
			if name == "blocked" {
				said, client = "the hub does not connect to this address", netguard.New(func() bool { return false })
			}
			ctx, cancel := context.WithTimeout(t.Context(), sendTimeout)
			_, err := Send(ctx, client, config, Message{Event: Firing, Title: "disk", Urgency: "wake"})
			cancel()
			if err == nil {
				t.Fatalf("%s: the send did not fail", name)
			}
			got := failureLine(Firing, "phone", err.Error(), err, "")
			if want := "Alert to phone failed: " + said + ". Gave up."; got != want {
				t.Errorf("%s: %q, want %q", name, got, want)
			}
		}
	}
}
