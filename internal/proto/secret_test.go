package proto

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestFR_AGENT_02_E1_06_TheProposedSecretFollowsThePatternOfOpenAPI(t *testing.T) {
	pattern := regexp.MustCompile(loadSpec(t).Components.Schemas["AgentEnrollRequest"].Value.Properties["agent_secret"].Value.Pattern)
	tail := strings.Repeat("aZ09_-", 7) + "x"
	for _, secret := range []string{
		"hwa_" + tail, "hwa_" + tail[1:], "hwa_" + tail + "A", "hwe_" + tail, "hwa_" + tail[:42] + "=", "hwa_" + tail[:42] + " ",
		"hwa_" + tail + "\n", "x", "hwa_" + tail[:42] + "+",
	} {
		if got := Secret(secret).Valid(); got != pattern.MatchString(secret) {
			t.Errorf("%q: valid=%t", secret, got)
		}
	}
	seen := map[Secret]bool{}
	for range 100 {
		s := Secret(NewSecret("hwa_"))
		if !s.Valid() || !pattern.MatchString(string(s)) || seen[s] {
			t.Fatal(s)
		}
		seen[s] = true
	}
}

func TestFR_AGENT_02_E1_06_NullAndEmptyAreNotTheSameAsAbsent(t *testing.T) {
	for field, want := range map[string]struct {
		present, malformed bool
	}{
		``:                        {},
		`,"agent_secret":null`:    {present: true},
		`,"agent_secret":""`:      {present: true},
		`,"agent_secret":"short"`: {present: true},
		`,"agent_secret":1`:       {malformed: true},
		`,"agent_secret":{}`:      {malformed: true},
	} {
		var r EnrollRequest
		err := Decode(strings.NewReader(`{"protocol_version":1,"agent_version":"1","host":{"hostname":"a","cores":1,"ram_total_bytes":1}`+field+`}`), "", &r)
		if errors.Is(err, ErrMalformed) != want.malformed {
			t.Fatal(field, err)
		}
		if want.malformed {
			continue
		}
		var invalid *ValidationError
		if err := r.Validate(); errors.As(err, &invalid) != want.present || want.present && invalid.Field != "agent_secret" {
			t.Errorf("%q: %v", field, err)
		}
	}
}
