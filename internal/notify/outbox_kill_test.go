package notify_test

import (
	"database/sql/driver"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"modernc.org/sqlite"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
)

const (
	outboxChild = "HW_OUTBOX_CHILD_DIR"
	outboxDie   = "HW_OUTBOX_CHILD_DIE_SENDING"
)

func init() {
	sqlite.MustRegisterScalarFunction("hw_die", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		if os.Getenv(outboxChild) != "" {
			die()
		}
		return nil, nil
	})
}

func die() {
	syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

type journal struct {
	path   string
	status int
	die    bool
}

func (j *journal) Do(r *http.Request, o netguard.Options) (*http.Response, error) {
	f, err := os.OpenFile(j.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.WriteString(r.Header.Get("Title") + "\n"); err != nil {
		return nil, err
	}
	if j.die {
		die()
	}
	return &http.Response{StatusCode: j.status, Header: http.Header{}, Body: http.NoBody}, nil
}

func TestN2_ChildThatSends(t *testing.T) {
	t.Parallel()
	dir := os.Getenv(outboxChild)
	if dir == "" {
		t.Skip("only as a child of the kill test")
	}
	w := openQueueWorld(t, dir)
	to := &journal{path: filepath.Join(dir, "sent"), status: 200, die: os.Getenv(outboxDie) != ""}
	w.out = notify.NewOutbox(w.db, w.key, to, w.publish, w.clock, discard)
	w.step()
}

func TestNFR_10_N2_L6_AHubKilledAtAnyStepOfADeliveryLosesNoMessage(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, trigger   string
		hostwatch, drop bool
		sending, ack    bool
		ackAfter        bool
		deliveries      int
	}{
		{name: "after the receiver has the message", sending: true, deliveries: 2},
		{name: "inside the event insert", trigger: "AFTER INSERT ON incident_events", hostwatch: true, deliveries: 2},
		{name: "inside the incident update", trigger: "AFTER UPDATE ON incidents", hostwatch: true, deliveries: 2},
		{name: "inside the channel update", trigger: "AFTER UPDATE ON notification_channels", hostwatch: true, deliveries: 2},
		{name: "between the two databases", trigger: "BEFORE UPDATE ON notification_outbox", deliveries: 2},
		{name: "inside the queue update", trigger: "AFTER UPDATE ON notification_outbox", deliveries: 2},
		{name: "while dropping", trigger: "BEFORE UPDATE ON notification_outbox", drop: true},
		{name: "ARY142_2 acknowledged after a message that arrived and was not crossed off", trigger: "BEFORE UPDATE ON notification_outbox", ackAfter: true, deliveries: 1},
		{name: "ARY142_6 while writing that it was acknowledged", trigger: "AFTER INSERT ON incident_events", hostwatch: true, ack: true},
		{name: "ARY142_6 between writing it and dropping the message", trigger: "BEFORE UPDATE ON notification_outbox", ack: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			w := openQueueWorld(t, dir)
			phone := w.channel("phone")
			first, second := w.alert(phone), w.alert(phone)
			if c.drop {
				w.resolve(first)
			}
			if c.ack {
				w.ack(first)
			}
			trigger := ""
			if c.trigger != "" {
				trigger = "CREATE TRIGGER die " + c.trigger + " BEGIN SELECT hw_die(); END"
				if c.hostwatch {
					w.config(trigger)
				} else {
					w.metrics(trigger)
				}
			}
			if err := w.db.Close(); err != nil {
				t.Fatal(err)
			}

			child := exec.Command(os.Args[0], "-test.run=^TestN2_ChildThatSends$", "-test.count=1")
			child.Env = append(os.Environ(), outboxChild+"="+dir)
			if c.sending {
				child.Env = append(child.Env, outboxDie+"=1")
			}
			out, err := child.CombinedOutput()
			if child.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatal("the child was not killed: ", err, string(out))
			}

			w = openQueueWorld(t, dir)
			if trigger != "" {
				if c.hostwatch {
					w.config("DROP TRIGGER die")
				} else {
					w.metrics("DROP TRIGGER die")
				}
			}
			if c.ackAfter {
				w.ack(first)
			}
			to := &journal{path: filepath.Join(dir, "sent"), status: 200}
			w.out = notify.NewOutbox(w.db, w.key, to, w.publish, w.clock, discard)
			w.step()
			sent, err := os.ReadFile(to.path)
			if err != nil && !c.drop {
				t.Fatal(err)
			}
			count := func(incident string) int { return strings.Count(string(sent), "firing "+incident) }
			if count(first) != c.deliveries || count(second) != 1 {
				t.Fatalf("deliveries %d and %d:\n%s", count(first), count(second), sent)
			}
			state := map[bool]string{true: "dropped", false: "sent"}[c.drop || c.ack || c.ackAfter]
			want(t, "rows", w.rows(w.db.Metrics, "SELECT state FROM notification_outbox ORDER BY id"), []string{state, "sent"})
			if got := w.timeline(first); len(got) == 0 {
				t.Fatal("no trace")
			}
		})
	}
}
