// Copyright 2026 Haikei Labs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// finding is one place where the provider payload no longer fits the
// contract. It names the JSON path, the JSON type the provider sent and what
// the contract expects: never the provider value, so it is safe to publish.
type finding struct {
	Path     string // JSON path, $ is the response root
	Provider string // JSON type the provider sent: object, array, string, number, bool, null
	Expected string // what the contract declares there
	Unknown  bool   // the field is not in the contract at all
}

func (f finding) String() string {
	if f.Unknown {
		name := f.Path[strings.LastIndex(f.Path, ".")+1:]
		return fmt.Sprintf("%s: unknown field %q (provider %s, expected not in contract)", f.Path, name, f.Provider)
	}
	return fmt.Sprintf("%s: type mismatch (provider %s, expected %s)", f.Path, f.Provider, f.Expected)
}

// normalizeBody turns the raw provider body into the JSON the generated ops
// unmarshal, mirroring gen/go/kei/connection decodeGraphQL and decodeJSON:
// a GraphQL {"data": {...}} envelope is unwrapped (and its single root field
// when that is not a response field), and a top-level JSON array is wrapped
// into the response's sole list field. Checking the raw body instead would
// report every list op and every GraphQL op as drift.
func normalizeBody(body []byte, md protoreflect.MessageDescriptor, graphql bool) ([]byte, error) {
	body = bytes.TrimSpace(body)
	if graphql {
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, fmt.Errorf("graphql envelope: not a JSON object")
		}
		body = bytes.TrimSpace(env.Data)
		if len(body) == 0 || string(body) == "null" {
			return []byte("{}"), nil
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(body, &obj); err != nil {
			return nil, fmt.Errorf("graphql data: not a JSON object")
		}
		if len(obj) == 1 {
			for k, v := range obj {
				if fieldByKey(md, k) == nil {
					body = bytes.TrimSpace(v)
				}
			}
		}
	}
	if len(body) == 0 {
		return []byte("{}"), nil
	}
	if body[0] == '[' {
		fd := soleListField(md)
		if fd == nil {
			return nil, fmt.Errorf("top-level array but %s has no sole list field", md.Name())
		}
		wrapped, err := json.Marshal(map[string]json.RawMessage{fd.JSONName(): body})
		if err != nil {
			return nil, err
		}
		return wrapped, nil
	}
	return body, nil
}

func soleListField(md protoreflect.MessageDescriptor) protoreflect.FieldDescriptor {
	var found protoreflect.FieldDescriptor
	fields := md.Fields()
	for i := 0; i < fields.Len(); i++ {
		if fd := fields.Get(i); fd.IsList() {
			if found != nil {
				return nil
			}
			found = fd
		}
	}
	return found
}

func fieldByKey(md protoreflect.MessageDescriptor, k string) protoreflect.FieldDescriptor {
	if fd := md.Fields().ByJSONName(k); fd != nil {
		return fd
	}
	return md.Fields().ByName(protoreflect.Name(k))
}

// analyze walks the normalized body against the response descriptor and
// returns every misfit, sorted by path. It explains a strict-unmarshal
// failure without quoting any provider value.
func analyze(body []byte, md protoreflect.MessageDescriptor) []finding {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return []finding{{Path: "$", Provider: "invalid JSON", Expected: "JSON " + string(md.Name())}}
	}
	var out []finding
	checkMessage(md, v, "$", &out)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case json.Number:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "unknown"
}

func checkMessage(md protoreflect.MessageDescriptor, v any, path string, out *[]finding) {
	switch md.FullName() {
	case "google.protobuf.Value":
		return
	case "google.protobuf.Timestamp", "google.protobuf.Duration", "google.protobuf.FieldMask":
		want(v, path, "string", out, isString)
		return
	case "google.protobuf.Struct", "google.protobuf.Any", "google.protobuf.Empty":
		want(v, path, "object", out, isObject)
		return
	case "google.protobuf.ListValue":
		want(v, path, "array", out, isArray)
		return
	}
	if md.ParentFile() != nil && md.ParentFile().Package() == "google.protobuf" && strings.HasSuffix(string(md.Name()), "Value") {
		// Wrapper types (StringValue, Int64Value, ...) are their scalar.
		if fd := md.Fields().ByName("value"); fd != nil {
			checkSingular(fd, v, path, out)
		}
		return
	}
	obj, ok := v.(map[string]any)
	if !ok {
		*out = append(*out, finding{Path: path, Provider: jsonType(v), Expected: "object " + string(md.Name())})
		return
	}
	for k, fv := range obj {
		p := path + "." + k
		fd := fieldByKey(md, k)
		if fd == nil {
			*out = append(*out, finding{Path: p, Provider: jsonType(fv), Unknown: true})
			continue
		}
		checkField(fd, fv, p, out)
	}
}

func checkField(fd protoreflect.FieldDescriptor, v any, path string, out *[]finding) {
	if v == nil {
		return // protojson accepts null for any field
	}
	switch {
	case fd.IsList():
		arr, ok := v.([]any)
		if !ok {
			*out = append(*out, finding{Path: path, Provider: jsonType(v), Expected: "array of " + kindName(fd)})
			return
		}
		for i, e := range arr {
			p := fmt.Sprintf("%s[%d]", path, i)
			if e == nil && !acceptsNull(fd) {
				*out = append(*out, finding{Path: p, Provider: "null", Expected: kindName(fd)})
				continue
			}
			checkSingular(fd, e, p, out)
		}
	case fd.IsMap():
		obj, ok := v.(map[string]any)
		if !ok {
			*out = append(*out, finding{Path: path, Provider: jsonType(v), Expected: "object (map)"})
			return
		}
		for k, e := range obj {
			checkSingular(fd.MapValue(), e, path+"."+k, out)
		}
	default:
		checkSingular(fd, v, path, out)
	}
}

// acceptsNull reports whether protojson takes a JSON null as a list element
// of fd: only google.protobuf.Value and NullValue do.
func acceptsNull(fd protoreflect.FieldDescriptor) bool {
	if m := fd.Message(); m != nil {
		return m.FullName() == "google.protobuf.Value"
	}
	if e := fd.Enum(); e != nil {
		return e.FullName() == "google.protobuf.NullValue"
	}
	return false
}

func kindName(fd protoreflect.FieldDescriptor) string {
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return "object " + string(fd.Message().Name())
	case protoreflect.EnumKind:
		return "enum " + string(fd.Enum().Name())
	case protoreflect.StringKind, protoreflect.BytesKind:
		return "string"
	case protoreflect.BoolKind:
		return "bool"
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return "number"
	default:
		return "integer"
	}
}

func checkSingular(fd protoreflect.FieldDescriptor, v any, path string, out *[]finding) {
	if v == nil {
		return // a singular null is the field's default value
	}
	expected := kindName(fd)
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		checkMessage(fd.Message(), v, path, out)
	case protoreflect.StringKind, protoreflect.BytesKind:
		want(v, path, expected, out, isString)
	case protoreflect.BoolKind:
		want(v, path, expected, out, func(v any) bool { _, ok := v.(bool); return ok })
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		want(v, path, expected, out, func(v any) bool { return isNumber(v) || isString(v) })
	case protoreflect.EnumKind:
		switch x := v.(type) {
		case json.Number:
		case string:
			if fd.Enum().Values().ByName(protoreflect.Name(x)) == nil {
				*out = append(*out, finding{Path: path, Provider: "string (not an enum value)", Expected: expected})
			}
		default:
			*out = append(*out, finding{Path: path, Provider: jsonType(v), Expected: expected})
		}
	default: // integer kinds
		switch x := v.(type) {
		case json.Number:
			f, ok := new(big.Float).SetString(x.String())
			if !ok || !f.IsInt() {
				*out = append(*out, finding{Path: path, Provider: "number (not an integer)", Expected: expected})
			}
		case string:
		default:
			*out = append(*out, finding{Path: path, Provider: jsonType(v), Expected: expected})
		}
	}
}

func want(v any, path, expected string, out *[]finding, ok func(any) bool) {
	if !ok(v) {
		*out = append(*out, finding{Path: path, Provider: jsonType(v), Expected: expected})
	}
}

func isString(v any) bool { _, ok := v.(string); return ok }
func isNumber(v any) bool { _, ok := v.(json.Number); return ok }
func isObject(v any) bool { _, ok := v.(map[string]any); return ok }
func isArray(v any) bool  { _, ok := v.([]any); return ok }
