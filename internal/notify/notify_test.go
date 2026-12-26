package notify_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type hit struct {
	method, path, body string
	header             http.Header
}

type receiver struct {
	*httptest.Server
	mu   sync.Mutex
	hits []hit
}

func receive(t *testing.T, answer http.HandlerFunc) *receiver {
	t.Helper()
	r := &receiver{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.hits = append(r.hits, hit{req.Method, req.URL.RequestURI(), string(body), req.Header.Clone()})
		r.mu.Unlock()
		if answer != nil {
			answer(w, req)
		}
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) only(t *testing.T) hit {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.hits) != 1 {
		t.Fatalf("%d requests", len(r.hits))
	}
	return r.hits[0]
}

func send(c notify.Config, m notify.Message) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := notify.Send(ctx, testkit.Guard(), c, m)
	return got.Status, err
}

const markup = `<b>db</b> *x* _y_ & @everyone [a](http://evil.example) "q" 🔥 مرحبا`

var firing = notify.Message{Event: notify.Firing, Urgency: "wake", Title: markup, Link: "https://hw.example/#/incidents/inc_1",
	Alerts: []notify.Alert{{Title: markup, Host: "db-1", Value: "93%", Threshold: "90%", Seconds: 3900,
		Runbook: "- check the disk\n- " + markup}}}

func TestFR_NOTIF_05_1_06_1_NtfyGolden(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	status, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "TESTTOPIC", AccessToken: "tk_TESTTEST"}, firing)
	if status != 200 || err != nil {
		t.Fatal(status, err)
	}
	got := r.only(t)
	if got.method != "POST" || got.path != "/TESTTOPIC" || got.header.Get("Priority") != "5" || got.header.Get("Authorization") != "Bearer tk_TESTTEST" {
		t.Error(got.method, got.path, got.header)
	}
	title, err := new(mime.WordDecoder).DecodeHeader(got.header.Get("Title"))
	if strings.ContainsFunc(got.header.Get("Title"), func(r rune) bool { return r > unicode.MaxASCII }) {
		t.Error("the header is not ASCII", got.header.Get("Title"))
	}
	if err != nil || title != markup {
		t.Errorf("title %q %v", title, err)
	}
	want := "Host: db-1\nSeverity: critical\nhttps://hw.example/#/incidents/inc_1\n\nValue: 93% (threshold 90%)\nDuration: 1h 5m\n\n- check the disk\n- " + markup
	if got.body != want {
		t.Errorf("body:\n%q\nwant:\n%q", got.body, want)
	}
}

func TestFR_NOTIF_05_EveryEventHasItsLabelAndRecoveryItsDuration(t *testing.T) {
	t.Parallel()
	for event, want := range map[notify.Event]string{notify.Firing: "Disk full", notify.Repeat: "Still firing: Disk full",
		notify.Resolved: "Recovered: Disk full", notify.MuteExpired: "Still firing: Disk full (mute ended)", notify.Digest: "Disk full", notify.Test: "Disk full"} {
		r := receive(t, nil)
		m := notify.Message{Event: event, Urgency: "today", Title: "Disk full", Alerts: []notify.Alert{{Title: "Other", Seconds: 90061, Link: "https://hw.example/x"}}}
		if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, m); err != nil {
			t.Fatal(err)
		}
		got := r.only(t)
		if got.header.Get("Title") != want || got.header.Get("Priority") != "3" || got.header.Get("Authorization") != "" {
			t.Error(event, got.header)
		}
		head, duration := "Severity: warning", "Duration: 1d 1h"
		switch event {
		case notify.Digest:
			head = ""
		case notify.Resolved:
			head, duration = "", "Recovered after 1d 1h"
		case notify.Test:
			head = "This is a test. Nothing is wrong."
		}
		if got.body != strings.TrimPrefix(head+"\n\nOther\n"+duration+"\nhttps://hw.example/x", "\n\n") {
			t.Errorf("%s: %q", event, got.body)
		}
	}
}

func TestFR_NOTIF_05_3_L5_4_LongTextIsCutBetweenCharacters(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	long := strings.Repeat("🔥é", 4000)
	m := notify.Message{Event: notify.Firing, Urgency: "wake", Title: "a\r\nInjected: 1 " + long, Link: "https://hw.example/i",
		Alerts: []notify.Alert{{Runbook: "\x00bad\xff" + long}}}
	if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, m); err != nil {
		t.Fatal(err)
	}
	got := r.only(t)
	title, err := new(mime.WordDecoder).DecodeHeader(got.header.Get("Title"))
	if err != nil || utf8.RuneCountInString(title) != 120 || !utf8.ValidString(title) || !strings.HasSuffix(title, "…") ||
		strings.ContainsAny(title, "\r\n") || got.header.Get("Injected") != "" {
		t.Errorf("title %d %q %v", utf8.RuneCountInString(title), title, err)
	}
	if len(got.body) > 4096 || len(got.body) < 4090 || !utf8.ValidString(got.body) || !strings.HasSuffix(got.body, "…") ||
		strings.ContainsRune(got.body, 0) || !strings.Contains(got.body, "https://hw.example/i") {
		t.Error(len(got.body), got.body[:120])
	}
}

func TestFR_NOTIF_05_AValueStandsWithoutAThresholdAndNotTheOtherWayRound(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	m := notify.Message{Event: notify.Firing, Urgency: "today", Title: "t", Alerts: []notify.Alert{{Title: "a", Value: "5%"}, {Title: "b", Threshold: "9%"}}}
	if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, m); err != nil {
		t.Fatal(err)
	}
	if got := r.only(t).body; got != "Severity: warning\n\na\nValue: 5%\n\nb" {
		t.Errorf("%q", got)
	}
}

func TestFR_NOTIF_05_3_NtfyBodyOf4096BytesIsWholeAndOneMoreIsCut(t *testing.T) {
	t.Parallel()
	head := len("Severity: critical\n\n")
	for extra, want := range map[int]int{0: 4096, 1: 4096} {
		r := receive(t, nil)
		m := notify.Message{Event: notify.Firing, Urgency: "wake", Alerts: []notify.Alert{{Runbook: strings.Repeat("a", 4096-head+extra)}}}
		if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, m); err != nil {
			t.Fatal(err)
		}
		if got := r.only(t).body; len(got) != want || strings.HasSuffix(got, "…") != (extra > 0) {
			t.Error(extra, len(got), got[len(got)-10:])
		}
	}
}

func TestFR_NOTIF_03_2_05_AC_SEC_22_L5_5_AnswersBecomeFixedCodes(t *testing.T) {
	t.Parallel()
	for status, want := range map[int]string{200: "", 204: "", 301: "http_3xx (301)", 302: "http_3xx (302)", 404: "http_4xx (404)",
		429: "http_4xx (429)", 500: "http_5xx (500)", 101: "connect_failed (101)"} {
		elsewhere := receive(t, nil)
		r := receive(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", elsewhere.URL)
			w.Header().Set("Retry-After", "3600")
			if status == 101 {
				w.Header().Set("Connection", "Upgrade")
				w.Header().Set("Upgrade", "x")
			}
			w.WriteHeader(status)
			io.WriteString(w, "secret body SECRETTOPIC")
		})
		got, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "SECRETTOPIC"}, firing)
		text := ""
		if err != nil {
			text = err.Error()
		}
		if got != status || text != want {
			t.Errorf("%d: got %d %q, want %q", status, got, text, want)
		}
		if len(elsewhere.hits) != 0 {
			t.Error("redirect followed", status)
		}
	}
}

func TestFR_NOTIF_03_AC_SEC_22_SlowAndDeadReceivers(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	r := receive(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	got, err := notify.Send(ctx, testkit.Guard(), &notify.Ntfy{BaseURL: r.URL, Topic: "SECRETTOPIC"}, firing)
	if got.Status != 0 || err == nil || err.Error() != "timeout" {
		t.Error(got, err)
	}
	l, listenErr := net.Listen("tcp", "127.0.0.1:0")
	if listenErr != nil {
		t.Fatal(listenErr)
	}
	l.Close()
	_, err = send(&notify.Ntfy{BaseURL: "http://" + l.Addr().String(), Topic: "SECRETTOPIC"}, firing)
	if err == nil || err.Error() != "connect_failed" {
		t.Error(err)
	}
}

func TestFR_NOTIF_10_1_AC_SEC_09_ConnectingChecksTheTarget(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, base := range []string{r.URL, "http://169.254.169.254", "http://10.0.0.5"} {
		_, err := notify.Send(ctx, netguard.New(func() bool { return false }), &notify.Ntfy{BaseURL: base, Topic: "t"}, firing)
		var e *netguard.Error
		if !errors.As(err, &e) || e.Code != netguard.BlockedTarget {
			t.Error(base, err)
		}
	}
	if len(r.hits) != 0 {
		t.Error("loopback was reached")
	}
}

func brokenTokens(valid string) []string {
	return []string{valid + "\n", "\n" + valid, valid + "\r\nX-Evil: 1", valid + " ", " " + valid, valid + "\x00", "a b", "tök", valid + "%zz\x7f"}
}

func TestFR_NOTIF_05_AC_SEC_22_L5_2_BrokenNtfySecretsNeverAppearInAnError(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	for _, secret := range brokenTokens("SECRETVALUE") {
		for _, c := range []notify.Config{
			&notify.Ntfy{BaseURL: r.URL, Topic: "t", AccessToken: secret},
			&notify.Ntfy{BaseURL: r.URL, Topic: secret},
		} {
			if len(c.Check()) == 0 {
				t.Errorf("%q passes the check", secret)
			}
			if _, err := send(c, firing); err != nil && strings.Contains(err.Error(), "SECRET") {
				t.Errorf("%q: %v", secret, err)
			}
		}
	}
	for _, h := range r.hits {
		if h.header.Get("X-Evil") != "" {
			t.Error("header injected")
		}
	}
}

func TestFR_NOTIF_01_1_NtfyConfigIsChecked(t *testing.T) {
	t.Parallel()
	fields := func(c notify.Config) (out []string) {
		c.Normalize()
		for _, i := range c.Check() {
			out = append(out, i.Field)
		}
		return out
	}
	for _, good := range []notify.Ntfy{
		{Topic: "a"}, {Topic: strings.Repeat("a", 64), AccessToken: "tk_x"},
		{BaseURL: "http://ntfy.example:8080/sub/", Topic: "A_b-9"},
	} {
		if got := fields(&good); got != nil {
			t.Error(good, got)
		}
	}
	for want, bad := range map[string]notify.Ntfy{
		"topic":        {Topic: strings.Repeat("a", 65)},
		"base_url":     {BaseURL: "http://ntfy.example?x=1", Topic: "a"},
		"access_token": {Topic: "a", AccessToken: strings.Repeat("a", 257)},
	} {
		if got := fields(&bad); len(got) != 1 || got[0] != want {
			t.Error(want, got)
		}
	}
	for _, base := range []string{"ftp://ntfy.example", "ntfy.example", "http://ntfy.example#f", "http://ntfy.example/?", "http://", "http://a b", "http://ntfy.example/a\nb", "http://ntfy.example/" + strings.Repeat("a", 2048)} {
		if got := fields(&notify.Ntfy{BaseURL: base, Topic: "a"}); len(got) != 1 || got[0] != "base_url" {
			t.Error(base, got)
		}
	}
	c := &notify.Ntfy{Topic: "a"}
	c.Normalize()
	if field, to := c.Destination(); c.BaseURL != "https://ntfy.sh" || c.Summary() != "ntfy.sh" || field != "base_url" || to != "https://ntfy.sh" {
		t.Error(c.BaseURL, c.Summary())
	}
}

func unmarshal(t *testing.T, body string, into any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), into); err != nil {
		t.Fatal(err, body)
	}
}

func TestFR_NOTIF_02_ASealedConfigOpensOnlyWithItsKeyChannelAndType(t *testing.T) {
	t.Parallel()
	key, err := secrets.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := secrets.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "chn_00000000000000000000000000"
	sealed := key.Seal(secrets.ChannelConfig(id), []byte(`{"base_url":"https://ntfy.example","topic":"t"}`))
	got, ok := notify.Open(key, id, "ntfy", sealed)
	if ntfy, is := got.(*notify.Ntfy); !ok || !is || ntfy.Topic != "t" || ntfy.BaseURL != "https://ntfy.example" {
		t.Error(got, ok)
	}
	if empty, ok := notify.Open(other, id, "ntfy", sealed); ok || empty.Secrets()["topic"] != "" {
		t.Error("another key opened it", empty)
	}
	for _, bad := range []struct{ id, kind string }{{"chn_00000000000000000000000001", "ntfy"}, {id, "email"}} {
		if _, ok := notify.Open(key, bad.id, bad.kind, sealed); ok {
			t.Error(bad, "opened")
		}
	}
}
