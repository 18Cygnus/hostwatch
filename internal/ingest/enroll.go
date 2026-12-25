package ingest

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const maxName = 63

var (
	ErrInvalidToken  = errors.New("unknown enrollment token")
	ErrTokenExpired  = errors.New("the enrollment token has expired")
	ErrTokenRevoked  = errors.New("the enrollment token was revoked")
	ErrMaxHosts      = errors.New("the hub reached its host limit")
	ErrGroupNotFound = errors.New("group not found")
)

func (s *Service) CheckToken(ctx context.Context, token string) error {
	return s.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		_, err := usableToken(ctx, tx, token, s.clock.Now())
		return err
	})
}

func usableToken(ctx context.Context, tx *sqlitex.Tx, token string, now time.Time) (storeconfig.EnrollmentToken, error) {
	t, err := storeconfig.EnrollmentTokenByHash(ctx, tx, digest(token))
	switch {
	case errors.Is(err, storeconfig.ErrNotFound):
		err = ErrInvalidToken
	case err != nil:
	case t.ExpiresAt <= now.Unix():
		err = ErrTokenExpired
	case t.RevokedAt != nil:
		err = ErrTokenRevoked
	}
	return t, err
}

func (s *Service) Enroll(ctx context.Context, token, remoteIP string, r *proto.EnrollRequest) (proto.EnrollResponse, error) {
	now := s.clock.Now()
	secret := cmp.Or(string(r.AgentSecret), proto.NewSecret("hwa_"))
	hash := digest(secret)
	host := storeconfig.Host{
		ID:         ids.New(ids.Host, now),
		SecretHash: hash,
		Provider:   *cmp.Or(r.Provider, new(string)),
		Region:     *cmp.Or(r.Region, new(string)),
		Facts:      hostFacts(r.AgentVersion, &r.Host),
	}
	event, pinged := " enrolled", false
	response := proto.EnrollResponse{HostID: host.ID, AgentSecret: secret, ServerTime: now.UTC().Truncate(time.Second)}
	err := s.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		t, err := usableToken(ctx, tx, token, now)
		if err != nil {
			return err
		}
		settings, err := storeconfig.ReadAgentSettings(ctx, tx)
		if err != nil {
			return err
		}
		response.HubPublicURL, response.Hints = settings.PublicURL, s.hints(settings)
		err = storeconfig.HostBySecretHash(ctx, tx, hash, &response.HostID, &response.Name, &response.Group.ID, &response.Group.Name)
		if !errors.Is(err, storeconfig.ErrNotFound) {
			return err
		}
		count, err := storeconfig.CountHosts(ctx, tx)
		if err != nil {
			return err
		}
		if count >= settings.MaxHosts {
			return ErrMaxHosts
		}
		group := cmp.Or(*cmp.Or(r.Group, new(string)), t.GroupID, storeconfig.Ungrouped)
		response.Group.ID, response.Group.Name, err = storeconfig.FindGroup(ctx, tx, group)
		if errors.Is(err, storeconfig.ErrNotFound) {
			return ErrGroupNotFound
		}
		if err != nil {
			return err
		}
		if host.Name, err = freeName(ctx, tx, wantedName(r)); err != nil {
			return err
		}
		host.GroupID, host.TokenID = response.Group.ID, t.ID
		if err := storeconfig.InsertHost(ctx, tx, host, now.Unix()); err != nil {
			return err
		}
		if err := storeconfig.TagHost(ctx, tx, host.ID, t.TagIDsJSON); err != nil {
			return err
		}
		if err := storeconfig.UseEnrollmentToken(ctx, tx, t.ID, now.Unix()); err != nil {
			return err
		}
		response.Name = host.Name
		if t.AutoPing {
			if pinged, err = autoPing(ctx, tx, host, r.Host.Addresses, now); err != nil {
				return err
			}
			if !pinged {
				event = " enrolled without a ping check, it has no public address"
			}
		}
		s.remember(host.SecretHash, host.ID)
		return audit.Write(tx, now, audit.Entry{ActorLabel: "agent:" + host.ID, Action: "host.enroll", TargetType: "host", TargetID: host.ID,
			IP: remoteIP, Meta: map[string]any{"name": host.Name, "token_prefix": t.Prefix}})
	})
	if err != nil {
		s.Revoke(host.ID)
		return proto.EnrollResponse{}, err
	}
	if response.HostID != host.ID {
		return response, nil
	}
	if pinged && s.Alerts != nil {
		s.Alerts.Checked(host.ID)
	}
	ctx = context.WithoutCancel(ctx)
	err = s.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if !s.alive(host.ID) {
			return nil
		}
		if err := storemetrics.EnsurePresence(ctx, tx, host.ID, now.Unix()); err != nil {
			return err
		}
		return storemetrics.HostEnrolled(ctx, tx, host.ID, response.Name+event, now.Unix())
	})
	if err != nil {
		s.log.Error("enrolled host has no presence row or event yet", "host_id", host.ID, "error", err)
	}
	return response, nil
}

var publicOnly = netguard.New(func() bool { return false })

func autoPing(ctx context.Context, tx *sqlitex.Tx, h storeconfig.Host, addresses []string, now time.Time) (made bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	i := slices.IndexFunc(addresses, func(address string) bool {
		if _, err := netip.ParseAddr(address); err != nil {
			return false
		}
		_, err := publicOnly.Resolve(ctx, address)
		return err == nil
	})
	if i < 0 {
		return false, nil
	}
	c := storeconfig.NewCheck(now.Unix())
	c.ID, c.Name, c.Type, c.Target = ids.New(ids.Check, now), h.Name, "icmp", addresses[i]
	c.HostID, c.GroupID, c.AutoCreated = h.ID, h.GroupID, true
	return true, storeconfig.SaveCheck(ctx, tx, c)
}

func (s *Service) EnrollRefused(ctx context.Context, remoteIP, code string) error {
	ctx = context.WithoutCancel(ctx)
	return s.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return audit.Write(tx, s.clock.Now(), audit.Entry{ActorLabel: "system", Action: "host.enroll_failed", Outcome: "denied",
			IP: remoteIP, Meta: map[string]any{"code": code}})
	})
}

func wantedName(r *proto.EnrollRequest) string {
	if r.Name != nil {
		return *r.Name
	}
	name := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-' {
			return c
		}
		return '-'
	}, strings.ToLower(r.Host.Hostname))
	return name[:min(len(name), maxName)]
}

func freeName(ctx context.Context, tx *sqlitex.Tx, base string) (string, error) {
	name := base
	for n := 2; ; n++ {
		taken, err := storeconfig.HostNameTaken(ctx, tx, name)
		if err != nil || !taken {
			return name, err
		}
		suffix := "-" + strconv.Itoa(n)
		name = base[:min(len(base), maxName-len(suffix))] + suffix
	}
}
