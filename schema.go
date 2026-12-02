package purutoolsparser

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ---- JSON-schema helpers (no external deps) --------------------------------

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// unwrapSchema collapses nullable wrappers: anyOf/oneOf [X, null] -> X and
// type ["string","null"] -> "string".
func unwrapSchema(s map[string]any) map[string]any {
	if s == nil {
		return nil
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if arr, ok := s[key].([]any); ok {
			var non []map[string]any
			for _, it := range arr {
				if m := asMap(it); m != nil && m["type"] != "null" {
					non = append(non, m)
				}
			}
			if len(non) == 1 {
				return unwrapSchema(non[0])
			}
		}
	}
	return s
}

func schemaType(s map[string]any) string {
	s = unwrapSchema(s)
	if s == nil {
		return ""
	}
	switch t := s["type"].(type) {
	case string:
		return t
	case []any:
		for _, x := range t {
			if str, ok := x.(string); ok && str != "null" {
				return str
			}
		}
	}
	if s["properties"] != nil {
		return "object"
	}
	if s["items"] != nil {
		return "array"
	}
	return ""
}

// propSchema returns the schema of child `key`. For arrays any child name maps
// to the items schema (so <item>, <file>, <0> ... all work).
func propSchema(s map[string]any, key string) map[string]any {
	s = unwrapSchema(s)
	if s == nil {
		return nil
	}
	if props := asMap(s["properties"]); props != nil {
		if p := asMap(props[key]); p != nil {
			return p
		}
	}
	if schemaType(s) == "array" {
		return asMap(s["items"])
	}
	if ap := asMap(s["additionalProperties"]); ap != nil {
		return ap
	}
	return nil
}

func itemSchema(s map[string]any) map[string]any {
	s = unwrapSchema(s)
	if s == nil {
		return nil
	}
	return asMap(s["items"])
}

func propertyNames(s map[string]any) []string {
	s = unwrapSchema(s)
	props := asMap(s["properties"])
	names := make([]string, 0, len(props))
	for k := range props {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func requiredNames(s map[string]any) []string {
	s = unwrapSchema(s)
	var out []string
	switch r := s["required"].(type) {
	case []any:
		for _, x := range r {
			if str, ok := x.(string); ok {
				out = append(out, str)
			}
		}
	case []string:
		out = append(out, r...)
	}
	return out
}

// ---- entity helpers --------------------------------------------------------

var entityRe = regexp.MustCompile(`&(#x[0-9a-fA-F]+|#[0-9]+|lt|gt|amp|quot|apos);`)

func unescapeXML(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return entityRe.ReplaceAllStringFunc(s, func(m string) string {
		body := m[1 : len(m)-1]
		switch body {
		case "lt":
			return "<"
		case "gt":
			return ">"
		case "amp":
			return "&"
		case "quot":
			return `"`
		case "apos":
			return "'"
		}
		var n int64
		var err error
		if strings.HasPrefix(body, "#x") {
			n, err = strconv.ParseInt(body[2:], 16, 32)
		} else {
			n, err = strconv.ParseInt(body[1:], 10, 32)
		}
		if err != nil || n <= 0 || n > 0x10FFFF {
			return m
		}
		return string(rune(n))
	})
}

func escapeXMLText(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	return s
}

// ---- scalar conversion -----------------------------------------------------

var (
	intRe   = regexp.MustCompile(`^[+-]?\d+$`)
	floatRe = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)
)

// parseInteger converts a string to int64 (also accepts "3.0").
func parseInteger(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if intRe.MatchString(s) {
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	}
	if floatRe.MatchString(s) {
		f, err := strconv.ParseFloat(s, 64)
		if err == nil && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
			return int64(f), true
		}
	}
	return 0, false
}

func parseNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if !floatRe.MatchString(s) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, false
	}
	return f, true
}

func parseBool(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

func decodeJSON(s string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(s)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if dec.More() {
		return nil, false
	}
	return normalizeJSONNumbers(v), true
}

func normalizeJSONNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		f, _ := x.Float64()
		return f
	case []any:
		for i := range x {
			x[i] = normalizeJSONNumbers(x[i])
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = normalizeJSONNumbers(x[k])
		}
		return x
	}
	return v
}

// ---- strict validation (used by Puru) --------------------------------------

// validateValue checks `v` against `schema` and returns a normalized value.
// Strings are converted to the schema type only by exact, unambiguous rules
// ("42" -> 42, "true" -> true, JSON text -> array/object). Nothing is guessed.
func validateValue(v any, schema map[string]any, path string, strictKeys bool) (any, []string) {
	schema = unwrapSchema(schema)
	if schema == nil {
		return v, nil
	}
	var errs []string
	t := schemaType(schema)

	if s, ok := v.(string); ok {
		switch t {
		case "integer":
			n, ok := parseInteger(s)
			if !ok {
				return v, []string{fmt.Sprintf("%s: expected integer, got %q", path, truncate(s, 40))}
			}
			v = n
		case "number":
			f, ok := parseNumber(s)
			if !ok {
				return v, []string{fmt.Sprintf("%s: expected number, got %q", path, truncate(s, 40))}
			}
			v = f
		case "boolean":
			b, ok := parseBool(s)
			if !ok {
				return v, []string{fmt.Sprintf("%s: expected true or false, got %q", path, truncate(s, 40))}
			}
			v = b
		case "null":
			if strings.TrimSpace(s) != "null" {
				return v, []string{fmt.Sprintf("%s: expected null", path)}
			}
			v = nil
		case "array", "object":
			j, ok := decodeJSON(s)
			if !ok {
				return v, []string{fmt.Sprintf("%s: expected valid JSON %s", path, t)}
			}
			v = j
		}
	}

	switch t {
	case "string":
		if _, ok := v.(string); !ok {
			errs = append(errs, fmt.Sprintf("%s: expected string", path))
		}
	case "integer":
		switch x := v.(type) {
		case int64:
		case float64:
			if x != math.Trunc(x) {
				errs = append(errs, fmt.Sprintf("%s: expected integer", path))
			} else {
				v = int64(x)
			}
		default:
			errs = append(errs, fmt.Sprintf("%s: expected integer", path))
		}
	case "number":
		switch x := v.(type) {
		case int64:
			v = float64(x)
		case float64:
		default:
			errs = append(errs, fmt.Sprintf("%s: expected number", path))
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			errs = append(errs, fmt.Sprintf("%s: expected boolean", path))
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return v, append(errs, fmt.Sprintf("%s: expected array", path))
		}
		if mn, ok := num(schema["minItems"]); ok && float64(len(arr)) < mn {
			errs = append(errs, fmt.Sprintf("%s: needs at least %d items", path, int(mn)))
		}
		if mx, ok := num(schema["maxItems"]); ok && float64(len(arr)) > mx {
			errs = append(errs, fmt.Sprintf("%s: allows at most %d items", path, int(mx)))
		}
		if is := asMap(schema["items"]); is != nil {
			out := make([]any, len(arr))
			for i, it := range arr {
				nv, e := validateValue(it, is, fmt.Sprintf("%s[%d]", path, i), strictKeys)
				out[i] = nv
				errs = append(errs, e...)
			}
			v = out
		}
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return v, append(errs, fmt.Sprintf("%s: expected object", path))
		}
		out, e := validateObject(obj, schema, path, strictKeys)
		v = out
		errs = append(errs, e...)
	}

	if len(errs) == 0 {
		if enum, ok := schema["enum"].([]any); ok && len(enum) > 0 {
			found := false
			for _, e := range enum {
				if fmt.Sprint(e) == fmt.Sprint(v) {
					found = true
					break
				}
			}
			if !found {
				errs = append(errs, fmt.Sprintf("%s: %v is not one of %v", path, v, enum))
			}
		}
		if s, ok := v.(string); ok {
			if mn, ok := num(schema["minLength"]); ok && float64(len([]rune(s))) < mn {
				errs = append(errs, fmt.Sprintf("%s: shorter than minLength %d", path, int(mn)))
			}
			if mx, ok := num(schema["maxLength"]); ok && float64(len([]rune(s))) > mx {
				errs = append(errs, fmt.Sprintf("%s: longer than maxLength %d", path, int(mx)))
			}
			if p, ok := schema["pattern"].(string); ok && len(p) <= 256 {
				if re, err := regexp.Compile(p); err == nil && !re.MatchString(s) {
					errs = append(errs, fmt.Sprintf("%s: does not match pattern %s", path, p))
				}
			}
		}
		if f, ok := toFloat(v); ok {
			if mn, ok := num(schema["minimum"]); ok && f < mn {
				errs = append(errs, fmt.Sprintf("%s: below minimum %v", path, mn))
			}
			if mx, ok := num(schema["maximum"]); ok && f > mx {
				errs = append(errs, fmt.Sprintf("%s: above maximum %v", path, mx))
			}
		}
	}
	return v, errs
}

func validateObject(obj map[string]any, schema map[string]any, path string, strictKeys bool) (map[string]any, []string) {
	var errs []string
	props := asMap(schema["properties"])
	out := make(map[string]any, len(obj))
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ps := asMap(props[k])
		if props != nil && ps == nil {
			ap := schema["additionalProperties"]
			if apm := asMap(ap); apm != nil {
				ps = apm
			} else if strictKeys || ap == false {
				errs = append(errs, fmt.Sprintf("%s: unknown argument %q (allowed: %s)", path, k, strings.Join(propertyNames(schema), ", ")))
				continue
			}
		}
		nv, e := validateValue(obj[k], ps, path+"."+k, strictKeys)
		out[k] = nv
		errs = append(errs, e...)
	}
	for _, r := range requiredNames(schema) {
		if _, ok := out[r]; !ok {
			errs = append(errs, fmt.Sprintf("%s: missing required argument %q", path, r))
		}
	}
	return out, errs
}

func num(v any) (float64, bool) { return toFloat(v) }

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

// ---- prompt rendering helper ----------------------------------------------

func describeSchema(s map[string]any) string {
	s = unwrapSchema(s)
	if s == nil {
		return "any"
	}
	t := schemaType(s)
	if enum, ok := s["enum"].([]any); ok && len(enum) > 0 {
		parts := make([]string, len(enum))
		for i, e := range enum {
			parts[i] = fmt.Sprintf("%v", e)
		}
		return t + " (one of: " + strings.Join(parts, " | ") + ")"
	}
	if t == "array" {
		return "array of " + describeSchema(asMap(s["items"]))
	}
	if t == "" {
		return "any"
	}
	return t
}

func renderToolList(tools []Tool) string {
	var b strings.Builder
	for _, t := range tools {
		fmt.Fprintf(&b, "- %s", t.Name)
		if t.Description != "" {
			fmt.Fprintf(&b, ": %s", t.Description)
		}
		b.WriteString("\n")
		req := map[string]bool{}
		for _, r := range requiredNames(t.Schema) {
			req[r] = true
		}
		props := asMap(unwrapSchema(t.Schema)["properties"])
		for _, name := range propertyNames(t.Schema) {
			ps := asMap(props[name])
			r := "optional"
			if req[name] {
				r = "required"
			}
			desc, _ := ps["description"].(string)
			fmt.Fprintf(&b, "    * %s (%s, %s)", name, describeSchema(ps), r)
			if desc != "" {
				fmt.Fprintf(&b, " – %s", desc)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}
