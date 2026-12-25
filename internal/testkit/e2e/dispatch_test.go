package e2e

import (
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/run"
)

type receiver struct {
	mu   sync.Mutex
	got  []string
	body []string
}

func (r *receiver) ServeHTTP(_ http.ResponseWriter, q *http.Request) {
	body, _ := io.ReadAll(q.Body)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, "p"+q.Header.Get("Priority")+" "+q.Header.Get("Title"))
	r.body = append(r.body, string(body))
}

func (r *receiver) messages() (titles, bodies []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got), slices.Clone(r.body)
}

func TestFR_ALERT_06_NOTIF_05_L7_3_Diagram10_AHostThatDiesReachesThePhoneOnceAndSaysWhenItIsOver(t *testing.T) {
	w := newWorld(t)
	phone := &receiver{}
	listener, err := net.Listen("tcp", privateAddress(t)+":0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: phone, ReadHeaderTimeout: time.Minute}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	w.start()
	b := w.admin()
	b.want(200, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`)
	b.want(201, "POST", "/api/v1/channels", `{"name":"phone","type":"ntfy","default_urgencies":["wake"],
		"config":{"base_url":"http://`+listener.Addr().String()+`","topic":"alerts"}}`)
	a := w.agent("app", b.want(201, "POST", "/api/v1/enrollment-tokens", `{"ttl_seconds":3600,"auto_ping":false}`).text("secret"))
	if err := run.Enroll(context.Background(), a.options, false); err != nil {
		t.Fatal(err)
	}
	a.start()
	a.reports(time.Minute)
	w.pass(5 * time.Minute)
	a.stop()
	w.pass(3*time.Minute + 50*time.Second)
	w.sync()
	want := []string{"p5 app stopped reporting"}
	w.eventually("the phone rings", func() bool { got, _ := phone.messages(); return slices.Equal(got, want) })
	_, bodies := phone.messages()
	link := "Host: app\nSeverity: critical\n" + w.url + "/#/incidents/inc_"
	for _, part := range []string{link, "- Open the provider console"} {
		if !strings.Contains(bodies[0], part) {
			t.Fatalf("no %q in\n%s", part, bodies[0])
		}
	}
	w.kill()
	if id := w.database(false, "SELECT id FROM incidents"); !strings.Contains(bodies[0], link+strings.TrimPrefix(id, "inc_")+"\n") {
		t.Fatal("the link does not name the incident", id, bodies[0])
	}
	w.start()
	w.pass(3 * time.Minute)
	a.start()
	a.reports(2 * time.Minute)
	w.pass(2 * time.Minute)
	w.sync()
	want = append(want, "p3 Recovered: app stopped reporting")
	w.eventually("the phone hears it is over", func() bool { got, _ := phone.messages(); return slices.Equal(got, want) })
	_, bodies = phone.messages()
	if !strings.Contains(bodies[1], "Recovered after ") {
		t.Fatal(bodies[1])
	}
}
