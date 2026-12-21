package ids

import (
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
)

type Prefix string

const (
	Host          Prefix = "hst_"
	User          Prefix = "usr_"
	Check         Prefix = "chk_"
	Rule          Prefix = "rul_"
	Incident      Prefix = "inc_"
	Channel       Prefix = "chn_"
	Token         Prefix = "tok_"
	Session       Prefix = "ses_"
	Invite        Prefix = "inv_"
	Backup        Prefix = "bkp_"
	Group         Prefix = "grp_"
	Tag           Prefix = "tag_"
	Silence       Prefix = "sil_"
	Maintenance   Prefix = "mnt_"
	Audit         Prefix = "aud_"
	IncidentEvent Prefix = "iev_"
)

func New(p Prefix, now time.Time) string {
	return string(p) + ulid.MustNew(ulid.Timestamp(now), ulid.DefaultEntropy()).String()
}

func Valid(p Prefix, id string) bool {
	rest, ok := strings.CutPrefix(id, string(p))
	if !ok {
		return false
	}
	u, err := ulid.ParseStrict(rest)
	return err == nil && u.String() == rest
}
