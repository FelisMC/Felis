package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"

	contract "felis.lolicon.best/api"
)

// operation is a route as the contract describes it to someone who wants to call it.
type operation struct {
	Route       string          `json:"-"`
	Summary     string          `json:"-"`
	Description string          `json:"description,omitempty"`
	Parameters  []operationSlot `json:"parameters,omitempty"`
	// Body is the JSON schema of the request body.
	Body any `json:"body,omitempty"`

	words string
}

type operationSlot struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
	Schema      any    `json:"schema,omitempty"`
}

type contractContent map[string]struct {
	Schema any `json:"schema"`
}

func (c contractContent) jsonOnly() bool {
	for mediaType := range c {
		if mediaType != "application/json" {
			return false
		}
	}
	return true
}

type contractDocument struct {
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		Schemas map[string]any `json:"schemas"`
	} `json:"components"`
}

type contractOperation struct {
	OperationID string          `json:"operationId"`
	Summary     string          `json:"summary"`
	Description string          `json:"description"`
	Parameters  []operationSlot `json:"parameters"`
	RequestBody *struct {
		Content contractContent `json:"content"`
	} `json:"requestBody"`
	Responses map[string]struct {
		Content contractContent `json:"content"`
	} `json:"responses"`
}

// speaksJSON leaves out uploads, downloads and streams, which a tool call cannot carry.
func (o contractOperation) speaksJSON() bool {
	if o.RequestBody != nil && !o.RequestBody.Content.jsonOnly() {
		return false
	}
	for status, answer := range o.Responses {
		if strings.HasPrefix(status, "2") && !answer.Content.jsonOnly() {
			return false
		}
	}
	return true
}

// inline replaces references to schemas, except inside the schema they name.
func (d *contractDocument) inline(v any, within []string) any {
	switch v := v.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			name := strings.TrimPrefix(ref, "#/components/schemas/")
			if slices.Contains(within, name) {
				return map[string]any{"description": "another " + name}
			}
			return d.inline(d.Components.Schemas[name], append(slices.Clone(within), name))
		}
		out := make(map[string]any, len(v))
		for key, value := range v {
			out[key] = d.inline(value, within)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = d.inline(value, within)
		}
		return out
	default:
		return v
	}
}

// contractOperations are the JSON operations of the contract among routes, sorted by path.
func contractOperations(routes map[string]apiRoute) ([]operation, error) {
	var doc contractDocument
	if err := yaml.Unmarshal(contract.OpenAPI, &doc); err != nil {
		return nil, fmt.Errorf("read the API contract: %w", err)
	}
	var out []operation
	for route, rt := range routes {
		raw, ok := doc.Paths[rt.Pattern][strings.ToLower(rt.Method)]
		if !ok {
			return nil, fmt.Errorf("the API contract lacks %s", route)
		}
		var o contractOperation
		if err := json.Unmarshal(raw, &o); err != nil {
			return nil, fmt.Errorf("read %s of the API contract: %w", route, err)
		}
		if !o.speaksJSON() {
			continue
		}
		op := operation{
			Route: route, Summary: o.Summary, Description: o.Description, Parameters: o.Parameters,
			words: strings.ToLower(strings.Join([]string{route, o.OperationID, o.Summary, o.Description}, " ")),
		}
		for i := range op.Parameters {
			op.Parameters[i].Schema = doc.inline(op.Parameters[i].Schema, nil)
		}
		if o.RequestBody != nil {
			op.Body = doc.inline(o.RequestBody.Content["application/json"].Schema, nil)
		}
		out = append(out, op)
	}
	slices.SortFunc(out, func(a, b operation) int {
		_, pathA, _ := strings.Cut(a.Route, " ")
		_, pathB, _ := strings.Cut(b.Route, " ")
		return cmp.Or(strings.Compare(pathA, pathB), strings.Compare(a.Route, b.Route))
	})
	return out, nil
}

// routeTarget fills the names of a route pattern and refuses values that would lead to another route.
func routeTarget(pattern string, path map[string]string, query url.Values) (string, error) {
	segments := strings.Split(pattern, "/")
	used := 0
	for i, segment := range segments {
		name, ok := strings.CutPrefix(segment, "{")
		if !ok {
			continue
		}
		name = strings.TrimSuffix(name, "}")
		value := path[name]
		if value == "" || value == "." || value == ".." {
			return "", badOperation("path needs a value for %q", name)
		}
		segments[i] = url.PathEscape(value)
		used++
	}
	if used != len(path) {
		return "", badOperation("path has names that %s does not take", pattern)
	}
	target := strings.Join(segments, "/")
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	return target, nil
}

func badOperation(format string, a ...any) error {
	return newError(http.StatusBadRequest, "bad_request", format, a...)
}

// queryValues turns the scalars of JSON into the text that a path or a query carries.
func queryValues(in map[string]any) (url.Values, error) {
	out := url.Values{}
	for name, value := range in {
		switch v := value.(type) {
		case string:
			out.Set(name, v)
		case bool, float64:
			text, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			out.Set(name, string(text))
		default:
			return nil, errors.New("path and query take only strings, numbers and booleans")
		}
	}
	return out, nil
}
