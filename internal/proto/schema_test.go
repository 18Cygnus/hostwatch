package proto

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
)

var wireTypes = map[string]reflect.Type{
	"AgentEnrollRequest":  reflect.TypeFor[EnrollRequest](),
	"AgentEnrollResponse": reflect.TypeFor[EnrollResponse](),
	"AgentPushRequest":    reflect.TypeFor[PushRequest](),
	"AgentPushResponse":   reflect.TypeFor[PushResponse](),
}

var operations = map[string]struct{ path, request, status, response string }{
	"agentEnroll": {"/agent/v1/enroll", "AgentEnrollRequest", "201", "AgentEnrollResponse"},
	"agentPush":   {"/agent/v1/push", "AgentPushRequest", "200", "AgentPushResponse"},
}

func loadSpec(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func drift(at string, s *openapi3.SchemaRef, typ reflect.Type) (diffs []string) {
	add := func(format string, args ...any) { diffs = append(diffs, at+": "+fmt.Sprintf(format, args...)) }
	want, format := "", ""
	switch {
	case typ == reflect.TypeFor[time.Time]():
		want, format = "string", "date-time"
	case typ.Kind() == reflect.String:
		want = "string"
	case typ.Kind() == reflect.Int, typ.Kind() == reflect.Int64:
		want = "integer"
	case typ.Kind() == reflect.Float64:
		want = "number"
	case typ.Kind() == reflect.Bool:
		want = "boolean"
	case typ.Kind() == reflect.Slice:
		want = "array"
	case typ.Kind() == reflect.Struct:
		want = "object"
	default:
		add("unsupported Go type %s", typ)
		return diffs
	}
	got := slices.DeleteFunc(slices.Clone(s.Value.Type.Slice()), func(t string) bool { return t == "null" })
	if !slices.Equal(got, []string{want}) {
		add("openapi type %v, Go type %s", got, typ)
		return diffs
	}
	if (s.Value.Format == "date-time") != (format == "date-time") {
		add("openapi format %q, Go type %s", s.Value.Format, typ)
	}
	switch want {
	case "array":
		return append(diffs, drift(at+"[]", s.Value.Items, typ.Elem())...)
	case "object":
		seen := map[string]bool{}
		for f := range typ.Fields() {
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			seen[name] = true
			prop := s.Value.Properties[name]
			if prop == nil {
				add("Go field %s is not in openapi", name)
				continue
			}
			optional, pointer, elem := opts == "omitzero", f.Type.Kind() == reflect.Pointer, f.Type
			if pointer {
				elem = elem.Elem()
			}
			if required := slices.Contains(s.Value.Required, name); required == optional {
				add("%s: openapi required=%t, Go optional=%t", name, required, optional)
			}
			if nullable := prop.Value.Type.Includes("null"); nullable != (pointer && optional) {
				add("%s: openapi nullable=%t, Go pointer=%t optional=%t", name, nullable, pointer, optional)
			}
			diffs = append(diffs, drift(at+"."+name, prop, elem)...)
		}
		for name := range s.Value.Properties {
			if !seen[name] {
				add("openapi property %s has no Go field", name)
			}
		}
	}
	return diffs
}

func TestFR_METRIC_01_WireTypesMatchOpenAPI(t *testing.T) {
	doc := loadSpec(t)
	for id, op := range operations {
		item := doc.Paths.Value(op.path).Post
		if item.OperationID != id {
			t.Fatalf("%s: operationId %q, want %q", op.path, item.OperationID, id)
		}
		if ref := item.RequestBody.Value.Content["application/json"].Schema.Ref; ref != "#/components/schemas/"+op.request {
			t.Errorf("%s request schema %q", id, ref)
		}
		if ref := item.Responses.Value(op.status).Value.Content["application/json"].Schema.Ref; ref != "#/components/schemas/"+op.response {
			t.Errorf("%s response schema %q", id, ref)
		}
	}
	for name, typ := range wireTypes {
		for _, d := range drift(name, doc.Components.Schemas[name], typ) {
			t.Error(d)
		}
	}
}

func TestFR_METRIC_01_SchemaDriftIsDetected(t *testing.T) {
	cases := map[string]func(s *openapi3.Schema){
		"renamed": func(s *openapi3.Schema) {
			s.Properties["cpu"] = s.Properties["cpu_pct"]
			delete(s.Properties, "cpu_pct")
		},
		"retyped":      func(s *openapi3.Schema) { s.Properties["cpu_pct"].Value.Type = &openapi3.Types{"integer", "null"} },
		"required":     func(s *openapi3.Schema) { s.Required = append(s.Required, "cpu_pct") },
		"not nullable": func(s *openapi3.Schema) { s.Properties["cpu_pct"].Value.Type = &openapi3.Types{"number"} },
		"added":        func(s *openapi3.Schema) { s.Properties["temp_c"] = s.Properties["cpu_pct"] },
		"removed":      func(s *openapi3.Schema) { delete(s.Properties, "cpu_pct") },
		"format":       func(s *openapi3.Schema) { s.Properties["ts"].Value.Format = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			doc := loadSpec(t)
			mutate(doc.Components.Schemas["AgentSample"].Value)
			if len(drift("AgentPushRequest", doc.Components.Schemas["AgentPushRequest"], reflect.TypeFor[PushRequest]())) == 0 {
				t.Fatal("drift not detected")
			}
		})
	}
}
