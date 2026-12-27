package testkit

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
)

func MatchesContract(t testing.TB, contract *openapi3.T, method, path, url string, status int, header http.Header, body []byte) {
	t.Helper()
	item := contract.Paths.Value(path)
	err := openapi3filter.ValidateResponse(t.Context(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request: httptest.NewRequest(method, url, nil),
			Route:   &routers.Route{Spec: contract, Path: path, PathItem: item, Method: method, Operation: item.GetOperation(method)},
		},
		Status: status, Header: header, Body: io.NopCloser(bytes.NewReader(body)),
		Options: &openapi3filter.Options{IncludeResponseStatus: true},
	})
	if err != nil {
		t.Errorf("%s %s breaks the contract: %d %s: %v", method, url, status, body, err)
		return
	}
	mediaType, _, _ := mime.ParseMediaType(header.Get("Content-Type"))
	response := item.GetOperation(method).Responses.Status(status)
	if response == nil || response.Value.Content[mediaType] == nil {
		return
	}
	var value any
	if json.Unmarshal(body, &value) != nil {
		return
	}
	if extra := Unwritten(value, response.Value.Content[mediaType].Schema.Value); len(extra) > 0 {
		t.Errorf("%s %s answers %d with fields the contract does not name %q: %s", method, url, status, extra, body)
	}
}

func Unwritten(value any, schemas ...*openapi3.Schema) (extra []string) {
	properties := map[string][]*openapi3.Schema{}
	var items, values []*openapi3.Schema
	open := false
	for i := 0; i < len(schemas); i++ {
		schema := schemas[i]
		for _, part := range slices.Concat(schema.AllOf, schema.OneOf, schema.AnyOf) {
			schemas = append(schemas, part.Value)
		}
		for name, property := range schema.Properties {
			properties[name] = append(properties[name], property.Value)
		}
		if schema.Items != nil {
			items = append(items, schema.Items.Value)
		}
		if rest := schema.AdditionalProperties.Schema; rest != nil {
			values = append(values, rest.Value)
		}
		open = open || schema.AdditionalProperties.Has != nil && *schema.AdditionalProperties.Has
	}
	under := func(at string, child any, schemas []*openapi3.Schema) {
		for _, found := range Unwritten(child, schemas...) {
			extra = append(extra, "/"+at+found)
		}
	}
	switch value := value.(type) {
	case []any:
		for i, item := range value {
			under(strconv.Itoa(i), item, items)
		}
	case map[string]any:
		for name, child := range value {
			switch {
			case properties[name] != nil:
				under(name, child, properties[name])
			case values != nil:
				under(name, child, values)
			case !open && len(properties) > 0:
				extra = append(extra, "/"+name)
			}
		}
	}
	return extra
}
