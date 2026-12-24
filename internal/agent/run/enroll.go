package run

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	enrollRetries = 5
	rateRetries   = 3
	maxEnrollWait = time.Minute
	maybeCreated  = "If the hub already created the host, running this again returns that same host."
)

var (
	save        = creds.Save
	readPending = creds.ReadPending
)

func alreadyEnrolled(c creds.Credentials, err error, force bool) error {
	switch {
	case force || errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return &Error{ExitConfig, err}
	}
	return fail(1, "already enrolled as %q (%s), use --force to enroll as a new host", c.Name, c.HostID)
}

func hubKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	defaultPort := map[string]string{"http": ":80", "https": ":443"}[u.Scheme]
	return u.Scheme + "://" + strings.TrimSuffix(strings.ToLower(u.Host), defaultPort) + strings.TrimRight(u.EscapedPath(), "/")
}

func proposeSecret(o Options, current creds.Credentials) (proto.Secret, error) {
	path := creds.PendingPath(o.CredsFile)
	p, err := readPending(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
		return "", err
	}
	hub, machine := hubKey(o.HubURL), o.Source.MachineID()
	if p.HubURL != hub || p.MachineID != machine || !p.AgentSecret.Valid() || string(p.AgentSecret) == current.AgentSecret {
		p = creds.Pending{HubURL: hub, MachineID: machine, AgentSecret: proto.NewSecret()}
	}
	return p.AgentSecret, creds.SavePending(path, p)
}

func Enroll(ctx context.Context, o Options, force bool) error {
	before, err := creds.Read(o.CredsFile)
	if err := alreadyEnrolled(before, err, force); err != nil {
		return err
	}
	if o.HubURL == "" || o.Token == "" {
		return fail(ExitConfig, "enroll needs --hub (HW_HUB_URL) and --token (HW_TOKEN)")
	}
	hub, err := o.client(o.HubURL)
	if err != nil {
		return err
	}
	release, err := creds.Lock(ctx, o.CredsFile)
	switch {
	case errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, context.Canceled):
		return fail(ExitUnavailable, "another enrollment is still running: %w", err)
	case err != nil:
		return fail(ExitWrite, "cannot write the credentials, no host was created: %w", err)
	}
	defer release()
	current, err := creds.Read(o.CredsFile)
	if err := alreadyEnrolled(current, err, force && current.HostID == before.HostID); err != nil {
		return err
	}
	if err := creds.Prepare(o.CredsFile); err != nil {
		return fail(ExitWrite, "cannot write the credentials, no host was created: %w", err)
	}
	secret, err := proposeSecret(o, current)
	if err != nil {
		return fail(ExitWrite, "cannot keep the agent secret, no host was created: %w", err)
	}
	optional := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	req := proto.EnrollRequest{
		ProtocolVersion: version.ProtocolVersion,
		AgentVersion:    version.Version,
		Name:            optional(o.Name),
		Group:           optional(o.Group),
		Provider:        optional(o.Provider),
		Region:          optional(o.Region),
		AgentSecret:     secret,
		Host:            o.Source.Host(o.Source.Collect(ctx)),
	}
	if err := req.Validate(); err != nil {
		return &Error{ExitConfig, err}
	}
	resp, err := enroll(ctx, hub, o, req)
	if err != nil {
		return err
	}
	if resp.AgentSecret != string(secret) {
		o.Log.Warn("the hub is older than this agent and made its own secret, an interrupted enrollment can leave a second host: update the hub")
	}
	now := o.Clock.Now().UTC()
	err = save(o.CredsFile, creds.Credentials{
		Version: creds.Version, HubURL: o.HubURL, HostID: resp.HostID, AgentSecret: resp.AgentSecret, Name: resp.Name, EnrolledAt: now,
	})
	if stored, readErr := creds.Read(o.CredsFile); err == nil {
		creds.DropPending(creds.PendingPath(o.CredsFile), string(secret))
	} else if readErr == nil && stored.AgentSecret == resp.AgentSecret {
		o.Log.Warn("the credentials are on disk but may not survive a power cut", "error", err)
	} else {
		return fail(ExitWrite, "host %q (%s) was created on the hub but its credential could not be saved: %w. "+
			"Fix the permissions or free space for %s, then run the same command again with a valid token: the hub returns this host",
			resp.Name, resp.HostID, err, o.CredsFile)
	}
	state := creds.State{Version: creds.Version, State: string(client.Retrying), Since: now}
	if err := creds.SaveState(creds.StatePath(o.CredsFile), state); err != nil {
		o.Log.Warn("cannot write the agent state, hw agent status will be out of date", "error", err)
	}
	fmt.Fprintf(o.Out, "Enrolled as %q (%s) in group %q.\n", resp.Name, resp.HostID, resp.Group.Name)
	return nil
}

func enroll(ctx context.Context, hub *client.Client, o Options, req proto.EnrollRequest) (proto.EnrollResponse, error) {
	failures, limited := 0, 0
	for {
		stopNotice := context.AfterFunc(ctx, func() {
			o.Log.Warn("waiting for the hub to answer the enrollment, press Ctrl+C again to stop now")
		})
		resp, out := hub.Enroll(context.WithoutCancel(ctx), o.Token, req)
		stopNotice()
		var wait time.Duration
		switch {
		case out.Kind == client.Acked:
			return resp, nil
		case out.Status == 429 && limited < rateRetries:
			limited++
			wait = out.RetryAfter
		case out.Kind == client.Retry && unreachable(out.Status) && failures < enrollRetries:
			failures++
			wait = max(client.Backoff(failures, maxEnrollWait, rand.Float64()), out.RetryAfter)
		default:
			return resp, refusal(o, out)
		}
		o.Log.Warn("enrollment failed, will retry", "status", out.Status, "code", out.Code, "reason", out.Detail, "wait", wait)
		select {
		case <-ctx.Done():
			return resp, fail(ExitUnavailable, "enrollment interrupted. %s", maybeCreated)
		case <-clock.After(wait):
		}
	}
}

func refusal(o Options, out client.Outcome) error {
	message := map[string]string{
		"invalid_credentials":      "Token not recognised. Create a new one in Add host.",
		"enrollment_token_expired": "Token expired. Tokens last 15 minutes, 1 hour or 24 hours. Create a new one.",
		"enrollment_token_revoked": "Token was revoked.",
		"max_hosts_reached":        "The hub reached its host limit (hub_settings.max_hosts).",
		"group_not_found":          "Group " + o.Group + " does not exist.",
		"unsupported_protocol":     "This agent is too old or too new for the hub. Update it.",
	}[out.Code]
	switch {
	case message != "":
		return fail(1, "%s", message)
	case out.Status/100 == 2:
		return fail(1, "%s. %s", out.Detail, maybeCreated)
	case out.Kind == client.Rejected:
		return fail(1, "the hub refused the enrollment (status %d %s, request_id %s) %s. The hub may be older than this agent (%s): update the hub, then try again",
			out.Status, out.Code, out.RequestID, out.Detail, version.Version)
	case unreachable(out.Status):
		return fail(ExitUnavailable, "the hub at %s is not available (status %d) %s. %s", o.HubURL, out.Status, out.Detail, maybeCreated)
	}
	return fail(1, "the hub refused the enrollment (status %d %s, request_id %s) %s", out.Status, out.Code, out.RequestID, out.Detail)
}

func unreachable(status int) bool { return status == 0 || status >= 500 }
