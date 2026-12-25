package check

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/netguard"
)

const saveLookup = 5 * time.Second

var (
	ErrBlocked     = errors.New("check: the target address is not allowed")
	ErrCredentials = errors.New("check: the target must not hold a user name or password")
	ErrInvalid     = errors.New("check: the target is not valid for this type")
	hostname       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,63}(\.[A-Za-z0-9_-]{1,63})*\.?$`)
)

func CheckTarget(ctx context.Context, guard *netguard.Guard, t Type, target string) error {
	ctx, cancel := context.WithTimeout(ctx, saveLookup)
	defer cancel()
	host := target
	switch t {
	case HTTP:
		u, err := url.Parse(target)
		if err != nil || !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
			return ErrInvalid
		}
		host = u.Hostname()
	case TCP:
		h, port, err := net.SplitHostPort(target)
		if n, bad := strconv.ParseUint(port, 10, 16); err != nil || bad != nil || n == 0 {
			return ErrInvalid
		}
		host = h
	}
	if _, err := netip.ParseAddr(host); err != nil && (len(host) > 253 || !hostname.MatchString(host)) {
		return ErrInvalid
	}
	var err error
	if t == HTTP {
		err = guard.CheckURL(ctx, target)
	} else {
		_, err = guard.Resolve(ctx, host)
	}
	var refused *netguard.Error
	switch {
	case errors.Is(err, netguard.ErrCredentials):
		return ErrCredentials
	case errors.Is(err, netguard.ErrInvalidTarget):
		return ErrInvalid
	case errors.As(err, &refused) && refused.Code == netguard.BlockedTarget:
		return ErrBlocked
	}
	return nil
}
