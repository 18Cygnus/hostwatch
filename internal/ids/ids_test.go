package ids

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/testkit"
)

var All = []Prefix{Host, User, Check, Rule, Incident, Channel, Token, Session, Invite, Backup, Group, Tag, Silence, Maintenance, Audit, IncidentEvent}

func TestNewIsValidAndSortsByTime(t *testing.T) {
	c := testkit.NewClock()
	for _, p := range All {
		a := New(p, c.Now())
		if !Valid(p, a) {
			t.Fatalf("%s: %q not valid", p, a)
		}
		c.Advance(time.Millisecond)
		b := New(p, c.Now())
		if a >= b {
			t.Fatalf("%s: %q not before %q", p, a, b)
		}
	}
}

func TestValidRejects(t *testing.T) {
	good := New(Host, testkit.Epoch)
	for name, id := range map[string]string{
		"wrong prefix": New(User, testkit.Epoch),
		"short":        good[:29],
		"long":         good + "0",
		"bad char":     good[:10] + "U" + good[11:],
		"lowercase":    "hst_" + strings.ToLower(good[4:]),
		"empty":        "",
	} {
		if Valid(Host, id) {
			t.Errorf("%s: %q accepted", name, id)
		}
	}
}

func TestPrefixesMatchSchema(t *testing.T) {
	sql, err := os.ReadFile("../../spec/schema-hostwatch.sql")
	if err != nil {
		t.Fatal(err)
	}
	var want []Prefix
	for _, m := range regexp.MustCompile(`GLOB '([a-z]{3}_)\*'`).FindAllStringSubmatch(string(sql), -1) {
		if p := Prefix(m[1]); !slices.Contains(want, p) {
			want = append(want, p)
		}
	}
	slices.Sort(want)
	got := slices.Clone(All)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("ids.All = %s, schema = %s", join(got), join(want))
	}
}

func join(ps []Prefix) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = string(p)
	}
	return strings.Join(s, ",")
}
