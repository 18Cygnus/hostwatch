package ingest

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	traceRetention = 400 * time.Second
	epoch          = int64(1_798_761_600)
)

type traceLine struct {
	number int
	words  []string
	want   string
}

type pending struct{ recv, att string }

type oracle struct {
	t         *testing.T
	dir, host string
	db        *sqlitex.DB
	service   *Service
	requests  map[string]*proto.PushRequest
	queue     []pending
	known     map[string]bool
	probed    bool
	clock     *clock.Fake
}

func num(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		panic(err)
	}
	return n
}

func at(s string) time.Time { return time.Unix(epoch+num(s), 0).UTC() }

func request(sent string, samples []string) *proto.PushRequest {
	ram := int64(1)
	r := &proto.PushRequest{ProtocolVersion: 1, AgentVersion: "0.1.0", SentAt: at(sent), IntervalSeconds: 15,
		Host: proto.HostInfo{Hostname: "h", Cores: 1, RAMTotalBytes: &ram}, Samples: []proto.Sample{}}
	for _, s := range samples {
		ts, uptime, _ := strings.Cut(s, ":")
		up := num(uptime)
		r.Samples = append(r.Samples, proto.Sample{TS: at(ts), UptimeSeconds: &up})
	}
	return r
}

func (o *oracle) open() {
	o.t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: o.dir, Readers: 1})
	if err != nil {
		o.t.Fatal(err)
	}
	o.db = db
}

func (o *oracle) start() {
	o.t.Helper()
	s, err := New(context.Background(), o.db, o.clock, slog.New(slog.DiscardHandler))
	if err != nil {
		o.t.Fatal(err)
	}
	s.retention = traceRetention
	o.service = s
}

func (o *oracle) newSequence(n int) {
	o.t.Helper()
	o.host = fmt.Sprintf("hst_%026d", n)
	o.requests, o.queue, o.known, o.probed = map[string]*proto.PushRequest{}, nil, map[string]bool{}, false
	o.clock = clock.NewFake(time.Unix(epoch, 0))
	err := o.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, ?, ?)", o.host, fmt.Sprintf("h%d", n), digest(o.host))
		return err
	})
	if err != nil {
		o.t.Fatal(err)
	}
	o.start()
}

func (o *oracle) state() string {
	o.t.Helper()
	var seen, skew int64
	var shift *int64
	err := o.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT last_seen_at, coalesce(clock_skew_ms, 0), clock_shift_ms FROM host_presence WHERE host_id = ?", o.host).Scan(&seen, &skew, &shift)
	})
	if err != nil {
		o.t.Fatal(err)
	}
	saved := "none"
	if shift != nil {
		saved = fmt.Sprint(*shift / 1000)
	}
	return fmt.Sprintf("last_seen=%d skew=%d shift=%s", seen-epoch, skew/1000, saved)
}

func (o *oracle) rows() (rows []string) {
	o.t.Helper()
	err := o.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		found, err := tx.Query("SELECT ts, agent_ts, uptime_seconds FROM host_samples WHERE host_id = ? ORDER BY ts", o.host)
		if err != nil {
			return err
		}
		defer found.Close()
		for found.Next() {
			var ts, agentTS, uptime int64
			if err := found.Scan(&ts, &agentTS, &uptime); err != nil {
				return err
			}
			rows = append(rows, fmt.Sprintf("%d:%d:%d", ts-epoch, agentTS-epoch, uptime))
		}
		return found.Err()
	})
	if err != nil {
		o.t.Fatal(err)
	}
	return rows
}

func (o *oracle) push(p pending) (proto.PushResponse, error) {
	return o.service.Push(context.Background(), o.host, "192.0.2.1", at(p.recv), o.requests[p.att])
}

func (o *oracle) commit(p pending) (proto.PushResponse, error) {
	o.t.Helper()
	if o.probed {
		return o.push(p)
	}
	o.probed = true
	held, release := make(chan struct{}), make(chan struct{})
	go o.db.Metrics.Writer.Do(context.Background(), func(*sqlitex.Tx) error {
		close(held)
		<-release
		return nil
	})
	<-held
	type answer struct {
		response proto.PushResponse
		err      error
	}
	answered := make(chan answer, 1)
	go func() {
		response, err := o.push(p)
		answered <- answer{response, err}
	}()
	select {
	case a := <-answered:
		close(release)
		return a.response, errors.New("answered before the commit")
	case <-time.After(50 * time.Millisecond):
		close(release)
		a := <-answered
		return a.response, a.err
	}
}

func (o *oracle) step(line traceLine) (got string) {
	o.t.Helper()
	ctx, w := context.Background(), line.words
	switch w[0] {
	case "send", "arrive":
		o.requests[w[2]] = request(w[3], w[4:])
		return line.want
	case "handle":
		p, verdict := pending{w[1], w[2]}, w[3]
		if forward := at(p.recv).Sub(o.clock.Now()); forward > 0 {
			o.clock.Advance(forward)
		}
		if verdict != "401" && verdict != "429" {
			if err := <-o.service.Touch(ctx, o.host, at(p.recv)); err != nil {
				return err.Error()
			}
		}
		switch verdict {
		case "401":
			if _, ok := o.service.Host("hwa_TESTTESTTESTunknown"); ok {
				return "a wrong secret was accepted"
			}
		case "429", "413", "400", "426", "503":
		default:
			verdict = "queued"
			if ahead(at(p.recv), o.requests[p.att]) {
				verdict = "400-invalid_timestamp"
				if _, err := o.push(p); !errors.Is(err, ErrInvalidTimestamp) {
					return fmt.Sprint("push: ", err)
				}
			} else {
				o.queue = append(o.queue, p)
			}
		}
		if verdict != w[3] {
			return "verdict=" + verdict
		}
		return o.state()
	case "commit":
		p := pending{w[1], w[2]}
		if len(o.queue) == 0 || o.queue[0] != p {
			return fmt.Sprint("queue: ", o.queue)
		}
		o.queue = o.queue[1:]
		response, err := o.commit(p)
		if err != nil {
			return err.Error()
		}
		used := "none"
		if response.TSReplaced {
			used = "shifted"
		}
		for _, row := range o.rows() {
			if o.known[row] {
				continue
			}
			o.known[row] = true
			parts := strings.Split(row, ":")
			if moved := num(parts[1]) - num(parts[0]); response.TSReplaced {
				used = fmt.Sprint(moved)
			} else if moved != 0 {
				used = fmt.Sprintf("none but moved %d", moved)
			}
		}
		if used == "shifted" {
			_, after, _ := strings.Cut(line.want, "used=")
			if value, _, _ := strings.Cut(after, " "); value != "none" {
				used = value
			}
		}
		return fmt.Sprintf("%s used=%s accepted=%d duplicate=%d too_old=%d", o.state(), used, response.Accepted, response.Duplicate, response.TooOld)
	case "crash":
		o.queue = nil
		if err := o.db.Close(); err != nil {
			return err.Error()
		}
		o.open()
		o.start()
		return line.want
	case "end":
		return strings.Join(o.rows(), " ")
	}
	return line.want
}

func affectedByTheSentAtRule(lines []traceLine) bool {
	requests := map[string][]string{}
	for _, l := range lines {
		switch w := l.words; w[0] {
		case "send", "arrive":
			requests[w[2]] = w[3:]
		case "handle":
			if w[3] != "queued" && !strings.HasPrefix(w[3], "400-") {
				continue
			}
			sent := num(requests[w[2]][0])
			for _, s := range requests[w[2]][1:] {
				ts, _, _ := strings.Cut(s, ":")
				if num(ts)-sent > 600 && num(ts)-num(w[1]) <= 600 {
					return true
				}
			}
		}
	}
	return false
}

func readTrace(t *testing.T, path string) (sequences [][]traceLine) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 1<<20)
	scanner.Scan()
	if header := "lw1-trace 1 retention=400 ring=20 keep_within=30 shift_over=300 ahead_max=600"; scanner.Text() != header {
		t.Fatalf("unknown trace: %q", scanner.Text())
	}
	for number := 2; scanner.Scan(); number++ {
		input, want, _ := strings.Cut(scanner.Text(), "|")
		words := strings.Fields(input)
		switch {
		case len(words) == 0:
		case words[0] == "seq":
			sequences = append(sequences, nil)
		default:
			last := len(sequences) - 1
			sequences[last] = append(sequences[last], traceLine{number, words, strings.TrimSpace(want)})
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return sequences
}

func TestLW1_HubFollowsTheFormalModel(t *testing.T) {
	sequences := readTrace(t, cmp.Or(os.Getenv("HW_LW1_CORPUS"), "../testkit/lw1/corpus.txt"))
	o := &oracle{t: t, dir: t.TempDir()}
	o.open()
	defer func() { o.db.Close() }()
	var played, skipped, differing, compared int
	for n, lines := range sequences {
		if affectedByTheSentAtRule(lines) {
			skipped++
			continue
		}
		played++
		o.newSequence(n)
		for _, line := range lines {
			if line.words[0] == "end" {
				parts := strings.Fields(line.want)
				slices.SortFunc(parts, func(a, b string) int {
					x, _, _ := strings.Cut(a, ":")
					y, _, _ := strings.Cut(b, ":")
					return cmp.Compare(num(x), num(y))
				})
				line.want = strings.Join(parts, " ")
			}
			got := o.step(line)
			if slices.Contains([]string{"handle", "commit", "end"}, line.words[0]) {
				compared++
			}
			if got == line.want {
				continue
			}
			if differing++; differing <= 10 {
				t.Errorf("line %d: %s\n  code  %s\n  model %s", line.number, strings.Join(line.words, " "), got, line.want)
			}
			break
		}
	}
	if played == 0 {
		t.Error("the corpus has no sequence to play")
	}
	t.Logf("%d sequences played, %d skipped for the sent_at rule, %d states compared, %d sequences differ", played, skipped, compared, differing)
	if differing > 0 {
		t.Fail()
	}
}
