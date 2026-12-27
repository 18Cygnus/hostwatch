package testkit_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestAC_API_14_AFieldTheContractDoesNotNameIsFound(t *testing.T) {
	contract, err := openapi3.NewLoader().LoadFromFile("../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		schema, body string
		want         []string
	}{
		{"Problem", `{"code":"x","extra":1}`, []string{"/extra"}},
		{"Problem", `{"code":"x","errors":[{"field":"a"},{"field":"b","value":"c"}]}`, []string{"/errors/1/value"}},
		{"Host", `{"name":"a","group":{"id":"g","name":"n","secret":"s"},"presence":{"state":"online","ip":"x"},"latest":null}`, []string{"/group/secret", "/presence/ip"}},
		{"Me", `{"session":{"id":"ses_1","token":"x"}}`, []string{"/session/token"}},
		{"Channel", `{"secret_hints":{"topic":"WXYZ","anything":"is a map"},"config":{"base_url":"x"}}`, nil},
		{"SparklineResponse", `{"hosts":{"hst_1":[1,null]},"window":"24h"}`, []string{"/window"}},
		{"ChannelDeleted", `{"affected_rules":[{"id":"r","name":"n","urgency":"log","left_without_channel":true}]}`, nil},
	} {
		var value any
		if err := json.Unmarshal([]byte(c.body), &value); err != nil {
			t.Fatal(err)
		}
		got := testkit.Unwritten(value, contract.Components.Schemas[c.schema].Value)
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %s: found %q, want %q", c.schema, c.body, got, c.want)
		}
	}
}
