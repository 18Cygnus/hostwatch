package run

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/agent/collect"
	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
)

var lw1Corpus = flag.String("lw1.corpus", "../../testkit/lw1/corpus.txt", "lw1-trace 1 file to replay")

var lw1Epoch = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

type wireReply struct {
	status int
	body   string
	err    error
}

type wire struct {
	requests chan proto.PushRequest
	answers  chan wireReply
}

func (w wire) RoundTrip(r *http.Request) (*http.Response, error) {
	var req proto.PushRequest
	if err := proto.Decode(r.Body, r.Header.Get("Content-Encoding"), &req); err != nil {
		return nil, err
	}
	w.requests <- req
	a := <-w.answers
	if a.err != nil {
		return nil, a.err
	}
	return &http.Response{StatusCode: a.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(a.body))}, nil
}

type replayed struct {
	agent     *agent
	collector *collect.Collector
	wall      *clock.Fake
	wire      wire
	logs      bytes.Buffer
	waiting   chan reading
	running   chan struct{}
	now       time.Duration
	offset    int
	answered  int
}

func newReplayed(t *testing.T, credsFile string) *replayed {
	r := &replayed{
		wall:    clock.NewFake(lw1Epoch),
		wire:    wire{make(chan proto.PushRequest), make(chan wireReply)},
		waiting: make(chan reading, client.Capacity),
	}
	r.collector = collect.New(collect.Options{
		ProcRoot: filepath.Dir(credsFile) + "/proc", RootFS: "/", Clock: r.wall, Log: slog.New(slog.DiscardHandler),
	})
	o := Options{CredsFile: credsFile, Clock: r.wall, Log: slog.New(slog.NewTextHandler(&r.logs, nil)), Transport: r.wire}
	cred, err := creds.Read(credsFile)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := o.client(cred.HubURL)
	if err != nil {
		t.Fatal(err)
	}
	r.agent = &agent{Options: o, cred: cred, hub: hub, logged: map[string]time.Duration{}, elapsed: func() time.Duration { return r.now }}
	r.agent.interval.Store(int64(defaultInterval))
	r.agent.queue = client.NewQueue(0, defaultInterval)
	return r
}

func (r *replayed) at(now string) {
	seconds, _ := strconv.Atoi(now)
	r.now = time.Duration(seconds) * time.Second
	r.wall.Advance(lw1Epoch.Add(r.now + time.Duration(r.offset)*time.Second).Sub(r.wall.Now()))
}

func label(s proto.Sample) string {
	return fmt.Sprintf("%d:%d", s.TS.Unix()-lw1Epoch.Unix(), *s.UptimeSeconds)
}

func (r *replayed) warned() int {
	total := r.agent.rejected
	for _, line := range strings.Split(r.logs.String(), "\n") {
		if strings.Contains(line, `msg="hub rejected the batch`) {
			_, count, _ := strings.Cut(line, " samples=")
			n, _ := strconv.Atoi(count)
			total += n
		}
	}
	return total
}

func (r *replayed) state() string {
	limit := reflect.ValueOf(r.agent.queue).Elem().FieldByName("limit").Int()
	return fmt.Sprintf("ring=%d wait=%d limit=%d dropped=%d warned=%d",
		r.agent.queue.Len(), len(r.waiting), limit, r.agent.queue.Dropped, r.warned())
}

func (r *replayed) take(sample string) string {
	uptime, _ := strconv.ParseInt(sample[strings.Index(sample, ":")+1:], 10, 64)
	s := r.collector.Collect(context.Background())
	s.UptimeSeconds, s.Disks = &uptime, nil
	got := reading{s, proto.HostInfo{Hostname: "app", Cores: 1, RAMTotalBytes: new(int64)}}
	if r.running != nil {
		r.waiting <- got
	} else {
		r.agent.add(got, r.waiting)
	}
	return label(s)
}

func (r *replayed) send(t *testing.T) (batch []string, sentAt int64) {
	r.running = make(chan struct{})
	go func() {
		defer close(r.running)
		r.agent.push(context.Background())
	}()
	select {
	case req := <-r.wire.requests:
		for _, s := range req.Samples {
			batch = append(batch, label(s))
		}
		return batch, req.SentAt.Unix() - lw1Epoch.Unix()
	case <-r.running:
		t.Fatalf("the agent did not send: %s", r.logs.String())
		return nil, 0
	}
}

func (r *replayed) finish(a wireReply) {
	r.wire.answers <- a
	<-r.running
	r.running = nil
	select {
	case first := <-r.waiting:
		r.agent.add(first, r.waiting)
	default:
	}
}

func (r *replayed) answer(code string, batch int) wireReply {
	r.answered++
	pick := func(statuses ...int) wireReply {
		status := statuses[r.answered%len(statuses)]
		return wireReply{status: status, body: `{"code":"some_code","request_id":"req_TEST"}`}
	}
	switch code {
	case "ok":
		body, _ := json.Marshal(proto.PushResponse{ServerTime: lw1Epoch.Add(r.now), HostID: r.agent.cred.HostID, Accepted: batch})
		return wireReply{status: 200, body: string(body)}
	case "413":
		return pick(413)
	case "drop":
		return pick(400, 422)
	case "retry":
		return pick(401, 426, 429, 503)
	case "foreign":
		return wireReply{status: 200, body: "<html>sign in</html>"}
	}
	if r.answered%2 == 0 {
		return wireReply{err: errors.New("connection reset by peer")}
	}
	return pick(500, 502, 504)
}

func TestFR_AGENT_05_LW1_TheAgentMatchesTheModel(t *testing.T) {
	credsFile := filepath.Join(t.TempDir(), "credentials.json")
	err := creds.Save(credsFile, creds.Credentials{Version: 1, HubURL: hubURL, HostID: "hst_OLD", AgentSecret: oldSecret})
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(*lw1Corpus)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	if !lines.Scan() || !strings.HasPrefix(lines.Text(), "lw1-trace 1 ") {
		t.Fatalf("header %q", lines.Text())
	}
	var r *replayed
	var batch int
	var diverged bool
	sequences, checked, differences := 0, 0, map[string][]string{}
	abandon := func() {
		if r != nil && r.running != nil {
			r.finish(wireReply{err: errors.New("end of sequence")})
		}
	}
	for number := 2; lines.Scan(); number++ {
		input, expected, _ := strings.Cut(lines.Text(), "|")
		w, expected := strings.Fields(input), strings.TrimSpace(expected)
		if len(w) == 0 {
			continue
		}
		if w[0] == "seq" {
			abandon()
			r, diverged = newReplayed(t, credsFile), false
			sequences++
			continue
		}
		if diverged {
			continue
		}
		var got, want, what string
		switch w[0] {
		case "clock":
			r.offset, _ = strconv.Atoi(w[1])
			continue
		case "take":
			r.at(w[1])
			ts := r.take(w[2])
			got, want = ts+" "+r.state(), w[2]+" "+expected
			what = "take"
		case "send":
			r.at(w[1])
			sent, sentAt := r.send(t)
			batch = len(sent)
			got, want = fmt.Sprint(sentAt, " ", sent), fmt.Sprint(w[3], " ", w[4:])
			what = "send"
		case "fail", "foreign", "reply":
			r.at(w[1])
			code := w[0]
			if code == "reply" {
				code = w[3]
			}
			r.finish(r.answer(code, batch))
			got, want = r.state(), expected
			what = "after " + code
		default:
			continue
		}
		checked++
		if got != want {
			diverged = true
			kind := what + ": " + strings.Join(differing(got, want), " ")
			differences[kind] = append(differences[kind], fmt.Sprintf("line %d: %s\n\t\tagent %s\n\t\tmodel %s", number, lines.Text(), got, want))
		}
	}
	abandon()
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, found := range differences {
		total += len(found)
	}
	t.Logf("lw1: %d sequences, %d lines checked, %d sequences differ", sequences, checked, total)
	for kind, found := range differences {
		t.Errorf("%q in %d sequences, first at %s", kind, len(found), found[0])
	}
}

func differing(got, want string) []string {
	g, w := strings.Fields(got), strings.Fields(want)
	if len(g) != len(w) {
		return []string{"shape"}
	}
	var out []string
	for i := range g {
		if g[i] != w[i] {
			name, _, found := strings.Cut(w[i], "=")
			if !found {
				name = "value"
			}
			out = append(out, name)
		}
	}
	return slices.Compact(out)
}
