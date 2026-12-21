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
	idLength             = 30
	prefixLength         = 4
)

var All = []Prefix{Host, User, Check, Rule, Incident, Channel, Token, Session, Invite, Backup, Group, Tag, Silence, Maintenance, Audit, IncidentEvent}

func New(p Prefix, now time.Time) string {
	return string(p) + ulid.MustNew(ulid.Timestamp(now), ulid.DefaultEntropy()).String()
}

func Valid(p Prefix, id string) bool {
	if len(id) != idLength || !strings.HasPrefix(id, string(p)) {
		return false
	}
	_, err := ulid.ParseStrict(id[prefixLength:])
	return err == nil
}
