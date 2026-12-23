//go:build dev

package devtools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/version"
)

type seedOptions struct {
	email, password, setupCode string
	force                      bool
}

type seedSummary struct {
	GroupsCreated int      `json:"groups_created"`
	HostsCreated  int      `json:"hosts_created"`
	HostsSkipped  int      `json:"hosts_skipped"`
	Skipped       []string `json:"skipped"`
}

type session struct {
	http       *http.Client
	base, csrf string
}

func newSession(hubURL string) (*session, error) {
	agent, err := client.New(hubURL, true)
	if err != nil {
		return nil, err
	}
	agent.HTTP.Jar, err = cookiejar.New(nil)
	return &session{http: agent.HTTP, base: strings.TrimRight(hubURL, "/")}, err
}

func (s *session) origin() string {
	u, _ := url.Parse(s.base)
	return u.Scheme + "://" + u.Host
}

func (s *session) call(ctx context.Context, method, path string, in, out any) error {
	var body bytes.Buffer
	if in != nil {
		if err := json.MarshalWrite(&body, in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", s.origin())
	req.Header.Set("X-CSRF-Token", s.csrf)
	res, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		problem, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		return fmt.Errorf("%s %s: %d %s", method, path, res.StatusCode, bytes.TrimSpace(problem))
	}
	if out == nil {
		return nil
	}
	return json.UnmarshalRead(res.Body, out, json.MatchCaseInsensitiveNames(true))
}

func (s *session) signIn(ctx context.Context, email, password, setupCode string) error {
	var status struct {
		NeedsSetup *bool `json:"needs_setup"`
	}
	if err := s.call(ctx, "GET", "/api/v1/setup/status", nil, &status); err != nil || status.NeedsSetup == nil {
		return fmt.Errorf("no hostwatch hub at %s: %w", s.base, cmp.Or(err, errors.New("the reply has no needs_setup")))
	}
	path, body := "/api/v1/auth/login", map[string]any{"email": email, "password": password}
	if *status.NeedsSetup {
		if setupCode == "" {
			return fmt.Errorf("the hub has no user yet: pass --setup-code from the hub log or hw bootstrap-token")
		}
		path = "/api/v1/setup/bootstrap"
		body = map[string]any{"setup_code": setupCode, "recovery_key_saved": true, "email": email, "display_name": "Dev admin",
			"password": password, "public_url": s.origin(), "timezone": "UTC"}
	}
	var signedIn struct {
		CSRFToken string `json:"csrf_token"`
	}
	err := s.call(ctx, "POST", path, body, &signedIn)
	s.csrf = signedIn.CSRFToken
	return err
}

func (s *session) enrollmentToken(ctx context.Context) (id, secret string, err error) {
	var created struct {
		Token  struct{ ID string }
		Secret string
	}
	err = s.call(ctx, "POST", "/api/v1/enrollment-tokens", map[string]any{"label": "hw dev", "ttl_seconds": 900}, &created)
	return created.Token.ID, created.Secret, err
}

func list[T any](ctx context.Context, s *session, path string) ([]T, error) {
	var out []T
	for cursor := ""; ; {
		var page struct {
			Items      []T
			NextCursor string `json:"next_cursor"`
		}
		if err := s.call(ctx, "GET", path+"?limit=200&cursor="+url.QueryEscape(cursor), nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if cursor = page.NextCursor; cursor == "" {
			return out, nil
		}
	}
}

type named struct{ Name string }

type listedHost struct{ Name, Address string }

func seedHub(ctx context.Context, hubURL string, o seedOptions, log io.Writer) (_ any, err error) {
	s, err := newSession(hubURL)
	if err != nil {
		return nil, err
	}
	if err := s.signIn(ctx, o.email, o.password, o.setupCode); err != nil {
		return nil, err
	}
	hosts, err := list[listedHost](ctx, s, "/api/v1/hosts")
	if err != nil {
		return nil, err
	}
	var others []string
	for _, h := range hosts {
		if !slices.ContainsFunc(fixtures, func(f fixture) bool { return f.name == h.Name && f.address == h.Address }) {
			others = append(others, h.Name)
		}
	}
	if len(others) > 0 && !o.force {
		return nil, fmt.Errorf("the hub has hosts that hw dev seed did not create (%d, such as %s): pass --force to add the seed hosts next to them",
			len(others), strings.Join(others[:min(len(others), 3)], ", "))
	}
	summary := &seedSummary{Skipped: []string{"checks", "alert_rules", "incidents", "channels"}}
	fmt.Fprintf(log, "skipped %s: the hub has no API for them yet\n", strings.Join(summary.Skipped, ", "))

	groups, err := list[named](ctx, s, "/api/v1/groups")
	if err != nil {
		return summary, err
	}
	var missing []fixture
	for _, f := range fixtures {
		if slices.ContainsFunc(hosts, func(h listedHost) bool { return h.Name == f.name }) {
			summary.HostsSkipped++
			continue
		}
		missing = append(missing, f)
		if !slices.ContainsFunc(groups, func(g named) bool { return strings.EqualFold(g.Name, f.group) }) {
			if err := s.call(ctx, "POST", "/api/v1/groups", map[string]any{"name": f.group}, nil); err != nil {
				return summary, err
			}
			groups = append(groups, named{f.group})
			summary.GroupsCreated++
		}
	}
	if len(missing) == 0 {
		return summary, nil
	}

	tokenID, secret, err := s.enrollmentToken(ctx)
	if err != nil {
		return summary, err
	}
	defer func() {
		err = errors.Join(err, s.call(context.WithoutCancel(ctx), "DELETE", "/api/v1/enrollment-tokens/"+tokenID, nil, nil))
	}()
	agent, err := client.New(hubURL, true)
	if err != nil {
		return summary, err
	}
	for _, f := range missing {
		if err := f.add(ctx, s, agent, secret); err != nil {
			return summary, fmt.Errorf("host %s: %w", f.name, err)
		}
		summary.HostsCreated++
	}
	return summary, nil
}

func (f fixture) add(ctx context.Context, s *session, agent *client.Client, token string) (err error) {
	osName, ram := f.os, int64(f.ramGiB)<<30
	host := proto.HostInfo{Hostname: f.name, OSName: &osName, Arch: "amd64", Cores: f.cores, RAMTotalBytes: &ram, Addresses: []string{f.address}}
	request := proto.EnrollRequest{ProtocolVersion: version.ProtocolVersion, AgentVersion: version.Version,
		Name: &f.name, Group: &f.group, Provider: &f.provider, Region: &f.region, Host: host}
	enrolled, err := enroll(ctx, agent, token, request)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.call(context.WithoutCancel(ctx), "DELETE", "/api/v1/hosts/"+enrolled.HostID, nil, nil))
		}
	}()
	interval := 60
	if f.down {
		interval = 10
	}
	out := agent.Push(ctx, enrolled.AgentSecret, enrolled.HostID, proto.PushRequest{ProtocolVersion: version.ProtocolVersion,
		AgentVersion: version.Version, SentAt: clock.Real{}.Now().UTC(), IntervalSeconds: interval, Host: host, Samples: f.history()})
	if out.Kind != client.Acked {
		return fmt.Errorf("push: %d %s %s", out.Status, out.Code, out.Detail)
	}
	return s.call(ctx, "PATCH", "/api/v1/hosts/"+enrolled.HostID, map[string]any{"role": f.role}, nil)
}

func (f fixture) history() []proto.Sample {
	now := clock.Real{}.Now().UTC().Truncate(time.Second)
	var seed [32]byte
	copy(seed[:], f.name)
	random := rand.New(rand.NewChaCha8(seed))
	out := make([]proto.Sample, proto.MaxSamples)
	for i := range out {
		age := len(out) - 1 - i
		near := func(v, most float64) float64 {
			if age > 0 {
				v = min(most, v*(0.9+0.2*random.Float64()))
			}
			return v
		}
		out[i] = sample(now.Add(-time.Duration(age)*15*time.Second), reading{
			cpu: near(f.cpu, 100), mem: near(f.mem, 100), disk: f.disk, load: near(f.load, 1000), netMbps: near(f.netMbps, 10000),
			ramGiB: f.ramGiB, uptime: f.uptime - time.Duration(age)*15*time.Second,
		})
	}
	return out
}
