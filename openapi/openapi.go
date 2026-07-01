// Package openapi generates an OpenAPI 3.0 document from a neutral route
// description. It imports nothing from hush, so hush can depend on it without a
// cycle: hush translates its internal route metadata into []RouteDoc and calls
// Build. Generation is boot-only; it never runs on the request path.
//
// v0 assembles the document with map[string]any for expedience. v1 hardening
// swaps this for a typed-struct builder as the plan prescribes.
package openapi

import (
	"reflect"
	"sort"
	"strings"

	"github.com/bytedance/sonic"
)

// Info is the OpenAPI info block.
type Info struct {
	Title       string
	Version     string
	Description string
}

// RouteDoc is a transport/framework-neutral description of one route.
type RouteDoc struct {
	Method      string
	Path        string
	Summary     string
	Description string
	Tags        []string
	ReqType     reflect.Type
	RespType    reflect.Type
	RespStatus  int
}

// Build renders the OpenAPI 3.0 JSON document.
func Build(info Info, routes []RouteDoc) ([]byte, error) {
	if info.Version == "" {
		info.Version = "0.1.0"
	}
	if info.Title == "" {
		info.Title = "Hush API"
	}
	paths := map[string]any{}
	for _, r := range routes {
		p := convertPath(r.Path)
		item, ok := paths[p].(map[string]any)
		if !ok {
			item = map[string]any{}
			paths[p] = item
		}
		item[strings.ToLower(r.Method)] = operation(r)
	}
	doc := map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       info.Title,
			"version":     info.Version,
			"description": info.Description,
		},
		"paths": paths,
	}
	return sonic.Marshal(doc)
}

func operation(r RouteDoc) map[string]any {
	op := map[string]any{}
	if r.Summary != "" {
		op["summary"] = r.Summary
	}
	if r.Description != "" {
		op["description"] = r.Description
	}
	if len(r.Tags) > 0 {
		op["tags"] = r.Tags
	}
	if params := pathParams(r.Path); len(params) > 0 {
		op["parameters"] = params
	}
	if r.ReqType != nil {
		op["requestBody"] = map[string]any{
			"required": true,
			"content": map[string]any{
				"application/json": map[string]any{"schema": schemaOf(r.ReqType)},
			},
		}
	}
	status := r.RespStatus
	if status == 0 {
		status = 200
	}
	resp := map[string]any{"description": "OK"}
	if r.RespType != nil {
		resp["content"] = map[string]any{
			"application/json": map[string]any{"schema": schemaOf(r.RespType)},
		}
	}
	op["responses"] = map[string]any{strconvI(status): resp}
	return op
}

func pathParams(path string) []map[string]any {
	var out []map[string]any
	for _, seg := range strings.Split(path, "/") {
		if len(seg) > 0 && (seg[0] == ':' || seg[0] == '*') {
			out = append(out, map[string]any{
				"name":     seg[1:],
				"in":       "path",
				"required": true,
				"schema":   map[string]any{"type": "string"},
			})
		}
	}
	return out
}

// convertPath turns Hush patterns (:id, *rest) into OpenAPI templates ({id}).
func convertPath(path string) string {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if len(seg) > 0 && (seg[0] == ':' || seg[0] == '*') {
			segs[i] = "{" + seg[1:] + "}"
		}
	}
	return strings.Join(segs, "/")
}

// schemaOf renders a minimal JSON schema for a Go type (structs -> object with
// json-tagged properties).
func schemaOf(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		props := map[string]any{}
		var required []string
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.PkgPath != "" { // unexported
				continue
			}
			name, omit := jsonName(f)
			if name == "-" {
				continue
			}
			props[name] = schemaOf(f.Type)
			if !omit && strings.Contains(f.Tag.Get("validate"), "required") {
				required = append(required, name)
			}
		}
		out := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			sort.Strings(required)
			out["required"] = required
		}
		return out
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem())}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem())}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	default:
		return map[string]any{}
	}
}

func jsonName(f reflect.StructField) (name string, omitempty bool) {
	tag := f.Tag.Get("json")
	if tag == "" {
		return f.Name, false
	}
	parts := strings.Split(tag, ",")
	name = parts[0]
	if name == "" {
		name = f.Name
	}
	for _, p := range parts[1:] {
		if p == "omitempty" {
			omitempty = true
		}
	}
	return name, omitempty
}

func strconvI(n int) string {
	// small non-allocating-ish int->string for status codes 100..599
	if n <= 0 {
		return "0"
	}
	var buf [4]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
