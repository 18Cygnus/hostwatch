package notify_test

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/testkit"
	"github.com/18cygnus/hostwatch/internal/version"
)

func result(t *testing.T, c notify.Config) (notify.Result, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return notify.Send(ctx, testkit.Guard(), c, firing)
}

func TestFR_NOTIF_04_AFailureSaysWhetherAndWhenToTryAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status int
		after  string
		want   notify.Result
	}{
		{200, "", notify.Result{Status: 200}},
		{301, "", notify.Result{Status: 301, Final: true}},
		{400, "", notify.Result{Status: 400, Final: true}},
		{401, "", notify.Result{Status: 401, Final: true}},
		{404, "", notify.Result{Status: 404, Final: true}},
		{408, "", notify.Result{Status: 408}},
		{429, "65", notify.Result{Status: 429, RetryAfter: 65 * time.Second}},
		{429, "3600", notify.Result{Status: 429, RetryAfter: time.Hour}},
		{429, "3601", notify.Result{Status: 429, RetryAfter: time.Hour}},
		{429, "99999999999999999999", notify.Result{Status: 429, RetryAfter: time.Hour}},
		{429, "-5", notify.Result{Status: 429}},
		{429, "soon", notify.Result{Status: 429}},
		{429, "Wed, 21 Oct 2026 07:28:00 GMT", notify.Result{Status: 429}},
		{503, "7", notify.Result{Status: 503, RetryAfter: 7 * time.Second}},
		{500, "", notify.Result{Status: 500}},
		{101, "", notify.Result{Status: 101}},
	} {
		r := receive(t, func(w http.ResponseWriter, _ *http.Request) {
			if c.after != "" {
				w.Header().Set("Retry-After", c.after)
			}
			if c.status == 101 {
				w.Header().Set("Connection", "Upgrade")
				w.Header().Set("Upgrade", "x")
			}
			w.WriteHeader(c.status)
		})
		got, err := result(t, &notify.Ntfy{BaseURL: r.URL, Topic: "t"})
		if got != c.want || (err == nil) != (c.status == 200) {
			t.Errorf("%d %q: got %+v %v, want %+v", c.status, c.after, got, err, c.want)
		}
	}
}

func TestFR_NOTIF_04_ARequestThatCannotBeBuiltIsNotWorthRetryingAndADeadNetworkIs(t *testing.T) {
	t.Parallel()
	got, err := result(t, &notify.Ntfy{BaseURL: "http://192.0.2.1", Topic: "a\nb"})
	if got != (notify.Result{Final: true}) || err == nil || err.Error() != "connect_failed" {
		t.Error(got, err)
	}
	r := receive(t, nil)
	r.Close()
	if got, err = result(t, &notify.Ntfy{BaseURL: r.URL, Topic: "t"}); got != (notify.Result{}) || err == nil {
		t.Error(got, err)
	}
}

func TestFR_NOTIF_05_TheHubNamesItselfToTheReceiver(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	if _, err := result(t, &notify.Ntfy{BaseURL: r.URL, Topic: "t"}); err != nil {
		t.Fatal(err)
	}
	if got := r.only(t).header.Get("User-Agent"); got != "hostwatch/"+version.Version {
		t.Error(got)
	}
}

type answered struct{ closed bool }

func (a *answered) Do(*http.Request, netguard.Options) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: a}, nil
}

func (a *answered) Read([]byte) (int, error) { return 0, io.EOF }

func (a *answered) Close() error {
	a.closed = true
	return nil
}

func TestNFR_23_TheAnswerOfASendIsClosed(t *testing.T) {
	t.Parallel()
	client := &answered{}
	if _, err := notify.Send(t.Context(), client, &notify.Ntfy{BaseURL: "http://192.0.2.1", Topic: "t"}, firing); err != nil || !client.closed {
		t.Error(err, client.closed)
	}
}
