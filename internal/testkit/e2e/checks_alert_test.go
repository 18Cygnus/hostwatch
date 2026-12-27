package e2e

import (
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func privateAddress(t *testing.T) string {
	t.Helper()
	find := func() string {
		interfaces, err := net.Interfaces()
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range slices.DeleteFunc(interfaces, func(i net.Interface) bool { return i.Flags&net.FlagUp == 0 }) {
			addresses, err := i.Addrs()
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range addresses {
				if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
					return p.Addr().String()
				}
			}
		}
		return ""
	}
	if a := find(); a != "" {
		return a
	}
	if out, err := exec.Command("ip", "addr", "add", "10.77.0.1/32", "dev", "lo").CombinedOutput(); err != nil {
		t.Fatalf("no private address to serve a check target on: %v %s", err, out)
	}
	return find()
}

type target struct {
	t       *testing.T
	address string
	net.Listener
}

func (g *target) up() {
	g.t.Helper()
	l, err := net.Listen("tcp", g.address)
	if err != nil {
		g.t.Fatal(err)
	}
	g.Listener, g.address = l, l.Addr().String()
	go func() {
		for c, err := l.Accept(); err == nil; c, err = l.Accept() {
			c.Close()
		}
	}()
}

const checkFailing = "/api/v1/alert-rules/rul_01JFSEED000000000000000002"

func TestFR_ALERT_04_FR_CHECK_10_FR_INC_08_L2_ARealHubFollowsItsCheckThroughOutagePauseKillAndDeletion(t *testing.T) {
	w := newWorld(t)
	service := &target{t: t, address: privateAddress(t) + ":0"}
	service.up()
	t.Cleanup(func() { service.Close() })
	w.start()
	b := w.admin()
	b.want(200, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`)
	id := b.want(201, "POST", "/api/v1/checks",
		`{"name":"web","type":"tcp","target":"`+service.address+`","interval_seconds":30,"timeout_seconds":5,"retries":0}`).text("id")

	type episode struct{ started, ended string }
	episodes := func() (out []episode) {
		for _, e := range b.want(200, "GET", checkFailing+"/history", "").at("episodes").([]any) {
			at := e.(map[string]any)
			ended, _ := at["ended_at"].(string)
			out = append(out, episode{at["started_at"].(string), ended})
		}
		slices.SortFunc(out, func(a, b episode) int { return strings.Compare(a.started, b.started) })
		return out
	}
	incidents := func() (out string) {
		for _, e := range episodes() {
			if e.ended == "" {
				out += "O"
			} else {
				out += "C"
			}
		}
		return out
	}
	reach := func(want string) episode {
		t.Helper()
		w.until("incidents "+want, 3*time.Minute, func() bool { return incidents() == want })
		return episodes()[len(want)-1]
	}
	stays := func(want string) {
		t.Helper()
		w.pass(2 * time.Minute)
		if got := incidents(); got != want {
			t.Fatal("incidents", got, "did not stay at", want)
		}
	}
	second := func(ok bool, since string) string {
		t.Helper()
		var at []string
		for _, r := range b.want(200, "GET", "/api/v1/checks/"+id+"/results?limit=100", "").at("items").([]any) {
			if row := r.(map[string]any); row["ok"] == ok && row["ts"].(string) > since {
				at = append(at, row["ts"].(string))
			}
		}
		if len(at) < 2 {
			t.Fatal("fewer than two results since", since, at)
		}
		slices.Sort(at)
		return at[1]
	}
	now := func() string { return w.hubTime().UTC().Truncate(time.Second).Format(time.RFC3339) }
	restart := func(reasons string) {
		t.Helper()
		w.kill()
		if got := w.database(false, "SELECT group_concat(coalesce(resolve_reason, status), ' ' ORDER BY opened_at) FROM incidents"); got != reasons {
			t.Fatal("after kill -9 the database holds", got, "not", reasons)
		}
		w.start()
	}
	status := func() any { return b.want(200, "GET", "/api/v1/checks/"+id, "").at("check", "status") }

	w.until("the check is up", time.Minute, func() bool { return status() == "ok" })

	off := now()
	service.Close()
	if got, want := reach("O").started, second(false, off); got != want {
		t.Fatal("opened at", got, "but the second failure was at", want)
	}
	if got := b.want(200, "GET", checkFailing, "").text("status", "state"); got != "firing" {
		t.Fatal("the rule is", got)
	}

	on := now()
	service.up()
	if got, want := reach("C").ended, second(true, on); got != want {
		t.Fatal("resolved at", got, "but the second success was at", want)
	}
	var history []string
	for _, item := range b.want(200, "GET", "/api/v1/events", "").list("items") {
		line := item.(map[string]any)
		if incident, _ := line["incident_id"].(string); incident != "" {
			history = append(history, line["text"].(string))
		} else {
			history = append(history, line["text"].(string)+", of no incident")
		}
	}
	if want := []string{"web recovered", "web is failing: the connection was refused"}; !slices.Equal(history, want) {
		t.Fatalf("one line for the failure and one for the recovery, got %q", history)
	}

	service.Close()
	reach("CO")
	b.want(200, "PATCH", "/api/v1/checks/"+id, `{"paused":true}`)
	if got := incidents(); got != "CC" {
		t.Fatal("pausing did not close the incident", got)
	}
	stays("CC")

	resumed := now()
	b.want(200, "PATCH", "/api/v1/checks/"+id, `{"paused":false}`)
	if got, want := reach("CCO").started, second(false, resumed); got != want {
		t.Fatal("opened at", got, "but the second failure after the resume was at", want)
	}

	restart("recovered check_paused open")
	stays("CCO")
	service.up()
	reach("CCC")

	service.Close()
	w.until("the first failure", time.Minute, func() bool { return status() == "crit" })
	restart("recovered check_paused recovered")
	reach("CCCO")

	b.want(204, "DELETE", "/api/v1/checks/"+id, "")
	if got := incidents(); got != "CCCC" {
		t.Fatal("deleting did not close the incident", got)
	}
	restart("recovered check_paused recovered check_deleted")
	stays("CCCC")
	w.kill()
	if got := w.database(true, "SELECT sum(kind = 'incident_opened'), sum(kind = 'incident_resolved') FROM hub_events"); got != "1|2" {
		t.Fatal("events", got)
	}
	w.intact()
}
