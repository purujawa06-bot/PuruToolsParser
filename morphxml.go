package purutoolsparser

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// DuplicatePolicy controls what happens when a string-typed argument appears
// more than once (<command>a</command><command>b</command>).
type DuplicatePolicy int

const (
	DuplicateError DuplicatePolicy = iota // reject the call (default, same as the original)
	DuplicateFirst
	DuplicateLast
)

// MorphXMLOptions configure the MorphXML parser.
type MorphXMLOptions struct {
	// Repair enables the heuristic pipeline (normalise "</ tag>", escape stray
	// '<', balance tags, plain-text body fallback). Default true via NewMorphXML.
	Repair bool
	// Duplicates policy for string-typed arguments.
	Duplicates DuplicatePolicy
	// Validate runs strict JSON-schema validation (required/enum/range...) after
	// the lenient coercion. Off by default to mirror the original behaviour.
	Validate bool
}

// MorphXML parses calls of the form
//
//	<tool_name>
//	  <arg1>value</arg1>
//	  <list><item>a</item><item>b</item></list>
//	</tool_name>
type MorphXML struct{ opts MorphXMLOptions }

// NewMorphXML builds the parser with Repair enabled. Pass options to override.
func NewMorphXML(opts ...func(*MorphXMLOptions)) *MorphXML {
	o := MorphXMLOptions{Repair: true}
	for _, f := range opts {
		f(&o)
	}
	return &MorphXML{opts: o}
}

func (m *MorphXML) Name() string { return "morphxml" }

// ---- finder ---------------------------------------------------------------

type foundCall struct {
	name       string
	start, end int
	content    string
	segment    string
}

func selfClosingRe(name string) *regexp.Regexp {
	// not goroutine-shared mutation: build per call (cheap) to stay race-free
	return regexp.MustCompile(`<\s*` + regexp.QuoteMeta(name) + `\s*/>`)
}

func openTagRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`<` + regexp.QuoteMeta(name) + `\s*>`)
}

func findCallsForName(text, name string) []foundCall {
	var calls []foundCall
	selfRe := selfClosingRe(name)
	openRe := openTagRe(name)
	idx := 0
	for idx < len(text) {
		open := openRe.FindStringIndex(text[idx:])
		self := selfRe.FindStringIndex(text[idx:])
		if open == nil && self == nil {
			break
		}
		if self != nil && (open == nil || self[0] < open[0]) {
			s, e := idx+self[0], idx+self[1]
			calls = append(calls, foundCall{name: name, start: s, end: e, segment: text[s:e]})
			idx = e
			continue
		}
		s := idx + open[0]
		contentStart := idx + open[1]
		innerEnd, closeEnd, ok := findMatchingClose(text, contentStart, name)
		if !ok {
			idx = contentStart
			continue
		}
		calls = append(calls, foundCall{name: name, start: s, end: closeEnd, content: text[contentStart:innerEnd], segment: text[s:closeEnd]})
		idx = closeEnd
	}
	return calls
}

var selfClosingRootBody = regexp.MustCompile(`^<([A-Za-z_][A-Za-z0-9_-]*)\s*\r?\n([\s\S]+?)\r?\n\s*/>\s*$`)

// repairSelfClosingRoot turns "<tool\n<a>1</a>\n/>" into "<tool>\n<a>1</a>\n</tool>".
func repairSelfClosingRoot(text string, names map[string]bool) (string, bool) {
	t := strings.TrimSpace(text)
	m := selfClosingRootBody.FindStringSubmatch(t)
	if m == nil || !names[m[1]] || strings.TrimSpace(m[2]) == "" || strings.Contains(m[2], "</"+m[1]+">") {
		return "", false
	}
	return "<" + m[1] + ">\n" + strings.TrimRight(m[2], " \t\r\n") + "\n</" + m[1] + ">", true
}

func findCalls(text string, tools []Tool) (parseText string, calls []foundCall) {
	parseText = text
	names := map[string]bool{}
	for _, t := range tools {
		if t.Name != "" {
			names[t.Name] = true
		}
	}
	collect := func(src string) []foundCall {
		var all []foundCall
		for n := range names {
			all = append(all, findCallsForName(src, n)...)
		}
		sort.Slice(all, func(i, j int) bool {
			if all[i].start != all[j].start {
				return all[i].start < all[j].start
			}
			return all[i].end > all[j].end
		})
		// drop calls nested inside an earlier call (e.g. tool tags inside a string arg)
		var out []foundCall
		last := -1
		for _, c := range all {
			if c.start < last {
				continue
			}
			out = append(out, c)
			last = c.end
		}
		return out
	}
	calls = collect(text)
	if len(calls) == 0 {
		if repaired, ok := repairSelfClosingRoot(text, names); ok {
			if rc := collect(repaired); len(rc) > 0 {
				return repaired, rc
			}
		}
	}
	return
}

// ---- Parse ----------------------------------------------------------------

func (m *MorphXML) Parse(text string, tools []Tool) *Result {
	res := &Result{Parser: m.Name()}
	if len(tools) == 0 {
		res.Segments = []Segment{{Kind: SegmentText, Text: text}}
		return res
	}
	parseText, calls := findCalls(text, tools)
	cur := 0
	pushText := func(s string) {
		if s != "" {
			res.Segments = append(res.Segments, Segment{Kind: SegmentText, Text: s})
		}
	}
	for _, fc := range calls {
		res.Attempted = true
		pushText(parseText[cur:fc.start])
		cur = fc.end
		tool, _ := findTool(tools, fc.name)
		args, err := m.parseArgs(fc.content, tool.Schema)
		if err == nil && m.opts.Validate && tool.Schema != nil {
			var verrs []string
			args, verrs = validateObject(args, unwrapSchema(tool.Schema), "args", false)
			if len(verrs) > 0 {
				err = fmt.Errorf("%s", strings.Join(verrs, "; "))
			}
		}
		if err != nil {
			res.addIssue(Error, "malformed-call", err.Error(), fc.name, fc.segment)
			pushText(fc.segment) // keep original text visible, like the original lib
			continue
		}
		call := ToolCall{ID: newCallID(), Name: fc.name, Input: args, Raw: fc.segment, Parser: m.Name(), Start: fc.start, End: fc.end}
		res.Calls = append(res.Calls, call)
		c := call
		res.Segments = append(res.Segments, Segment{Kind: SegmentToolCall, Call: &c})
	}
	pushText(parseText[cur:])

	// Detect opened-but-never-closed calls: that is an attempt that must be retried.
	covered := parseText
	for _, fc := range calls {
		covered = covered[:fc.start] + strings.Repeat(" ", fc.end-fc.start) + covered[fc.end:]
	}
	for _, t := range tools {
		if loc := openTagRe(t.Name).FindStringIndex(covered); loc != nil {
			res.Attempted = true
			res.addIssue(Error, "unclosed-call", fmt.Sprintf("<%s> was opened but never closed", t.Name), t.Name, covered[loc[0]:])
		}
	}
	return res
}

// ---- argument parsing -------------------------------------------------------

var (
	malformedCloseRe = regexp.MustCompile(`</\s+([A-Za-z0-9_:-]+)\s*>`)
	tagLikeRe        = regexp.MustCompile(`<[A-Za-z_/!?]`)
)

func normalizeCloseTags(s string) string { return malformedCloseRe.ReplaceAllString(s, "</$1>") }

// escapeInvalidLt replaces a '<' that cannot start a tag by &lt;.
func escapeInvalidLt(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '<' {
			var next byte
			if i+1 < len(s) {
				next = s[i+1]
			}
			valid := isNameStart(next) || next == '/' || next == '!' || next == '?'
			if !valid {
				// indexed tag <0> <1/>
				j := i + 1
				for j < len(s) && s[j] >= '0' && s[j] <= '9' {
					j++
				}
				if j > i+1 && j < len(s) && (s[j] == '>' || s[j] == '/') {
					valid = true
				}
			}
			if !valid {
				b.WriteString("&lt;")
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// balanceTags closes unclosed tags and drops stray closing tags.
func balanceTags(xml string) string {
	src := normalizeCloseTags(xml)
	var out strings.Builder
	var stack []string
	i := 0
	for i < len(src) {
		lt := strings.IndexByte(src[i:], '<')
		if lt < 0 {
			out.WriteString(src[i:])
			break
		}
		lt += i
		out.WriteString(src[i:lt])
		if lt+1 >= len(src) {
			break
		}
		if end, sp := skipSpecial(src, lt); sp {
			out.WriteString(src[lt:end])
			i = end
			continue
		}
		if src[lt+1] == '/' {
			p := lt + 2
			for p < len(src) && isSpace(src[p]) {
				p++
			}
			name, q := readTagName(src, p)
			gt := strings.IndexByte(src[q:], '>')
			end := len(src)
			closing := src[lt:]
			if gt >= 0 {
				end = q + gt + 1
				closing = src[lt:end]
			}
			idx := -1
			for k := len(stack) - 1; k >= 0; k-- {
				if stack[k] == name {
					idx = k
					break
				}
			}
			if idx >= 0 {
				for k := len(stack) - 1; k > idx; k-- {
					out.WriteString("</" + stack[k] + ">")
				}
				stack = stack[:idx]
				out.WriteString(closing)
			}
			i = end
			continue
		}
		p := lt + 1
		for p < len(src) && isSpace(src[p]) {
			p++
		}
		name, q := readTagName(src, p)
		gt := indexTagEnd(src, q)
		if gt < 0 {
			out.WriteString(src[lt:])
			i = len(src)
			break
		}
		r := gt - 1
		for r >= q && isSpace(src[r]) {
			r--
		}
		self := r >= q && src[r] == '/'
		out.WriteString(src[lt : gt+1])
		if !self && name != "" {
			stack = append(stack, name)
		}
		i = gt + 1
	}
	for k := len(stack) - 1; k >= 0; k-- {
		out.WriteString("</" + stack[k] + ">")
	}
	return out.String()
}

func (m *MorphXML) parseArgs(content string, schema map[string]any) (map[string]any, error) {
	if m.opts.Repair {
		if v := plainTextBodyFallback(content, schema); v != nil {
			return v, nil
		}
		pre := escapeInvalidLt(normalizeCloseTags(content))
		args, err := m.parseStrict(pre, schema)
		if err != nil {
			bal := escapeInvalidLt(balanceTags(content))
			var err2 error
			args, err2 = m.parseStrict(bal, schema)
			if err2 != nil {
				return nil, fmt.Errorf("failed to parse XML with repair heuristics: %v", err)
			}
		}
		repairAgainstSchema(args, schema, m)
		return args, nil
	}
	return m.parseStrict(content, schema)
}

// plainTextBodyFallback: <tool>just some text</tool> for tools that have a
// single required string argument.
func plainTextBodyFallback(content string, schema map[string]any) map[string]any {
	s := unwrapSchema(schema)
	props := asMap(s["properties"])
	if len(props) == 0 {
		return nil
	}
	var target string
	req := requiredNames(s)
	switch {
	case len(req) == 1 && schemaType(asMap(props[req[0]])) == "string":
		target = req[0]
	case len(props) == 1:
		for k := range props {
			if schemaType(asMap(props[k])) == "string" {
				target = k
			}
		}
	}
	trimmed := strings.TrimSpace(content)
	if target == "" || trimmed == "" || tagLikeRe.MatchString(trimmed) {
		return nil
	}
	return map[string]any{target: unescapeXML(trimmed)}
}

type dupList []any

func (m *MorphXML) parseStrict(content string, schema map[string]any) (map[string]any, error) {
	s := strings.TrimSpace(content)
	us := unwrapSchema(schema)
	schemaProps := asMap(us["properties"])

	// unwrap a redundant root: <tool><wrapper>...</wrapper></tool>
	if schemaProps != nil && strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		if _, sp := skipSpecial(s, 0); !sp && len(s) > 1 && s[1] != '/' {
			if name, q := readTagName(s, 1); name != "" && schemaProps[name] == nil {
				if gt := indexTagEnd(s, q); gt >= 0 && s[gt-1] != '/' {
					if ie, ce, ok := findMatchingClose(s, gt+1, name); ok && ce == len(s) {
						s = s[gt+1 : ie]
					}
				}
			}
		}
	}

	p := &xparser{src: s}
	nodes, err := p.parseChildren(schema, "")
	if err != nil {
		return nil, fmt.Errorf("failed to parse XML: %v", err)
	}
	obj, err := m.buildObject(nodes, schema)
	if err != nil {
		return nil, err
	}
	if len(obj) == 1 && schemaProps != nil {
		for k, v := range obj {
			if schemaProps[k] == nil {
				if inner, ok := v.(map[string]any); ok {
					obj = inner
				}
			}
		}
	}
	return obj, nil
}

func (m *MorphXML) buildObject(nodes []*xnode, schema map[string]any) (map[string]any, error) {
	obj := map[string]any{}
	var order []string
	for _, n := range nodes {
		if n.isText {
			continue
		}
		sub := propSchema(schema, n.name)
		val, err := m.elementValue(n, sub)
		if err != nil {
			return nil, err
		}
		if old, ok := obj[n.name]; ok {
			if dl, ok := old.(dupList); ok {
				obj[n.name] = append(dl, val)
			} else {
				obj[n.name] = dupList{old, val}
			}
		} else {
			obj[n.name] = val
			order = append(order, n.name)
		}
	}
	for _, k := range order {
		v := obj[k]
		sub := propSchema(schema, k)
		if dl, ok := v.(dupList); ok && schemaType(sub) == "string" && schemaType(schema) != "array" {
			switch m.opts.Duplicates {
			case DuplicateFirst:
				obj[k] = dl[0]
			case DuplicateLast:
				obj[k] = dl[len(dl)-1]
			default:
				return nil, fmt.Errorf("duplicate string tags for <%s> detected", k)
			}
			continue
		}
		obj[k] = coerce(v, sub)
	}
	return obj, nil
}

func (m *MorphXML) elementValue(n *xnode, schema map[string]any) (any, error) {
	if len(n.children) == 0 {
		return "", nil
	}
	if n.raw {
		return rawString(n.children[0].text), nil
	}
	onlyText := true
	for _, c := range n.children {
		if !c.isText {
			onlyText = false
			break
		}
	}
	if onlyText {
		var b strings.Builder
		for _, c := range n.children {
			b.WriteString(c.text)
		}
		return b.String(), nil
	}
	obj, err := m.buildObject(n.children, schema)
	if err != nil {
		return nil, err
	}
	var text strings.Builder
	for _, c := range n.children {
		if c.isText {
			text.WriteString(c.text)
		}
	}
	if t := strings.TrimSpace(text.String()); t != "" {
		obj["#text"] = t
	}
	return obj, nil
}

var cdataOnlyRe = regexp.MustCompile(`^\s*<!\[CDATA\[([\s\S]*)\]\]>\s*$`)

// rawString post-processes a raw string-argument body: unwrap a lone CDATA,
// otherwise decode entities; drop the single leading/trailing newline that
// models add for readability.
func rawString(raw string) string {
	if m := cdataOnlyRe.FindStringSubmatch(raw); m != nil && strings.Count(raw, "<![CDATA[") == 1 {
		raw = m[1]
	} else {
		raw = unescapeXML(raw)
	}
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "\r"), "\n")
	trimmed := strings.TrimRight(raw, " \t")
	if strings.HasSuffix(trimmed, "\n") {
		raw = strings.TrimSuffix(strings.TrimSuffix(trimmed, "\n"), "\r")
	}
	return raw
}

// coerce converts the DOM-ish value into the schema's types (lenient).
func coerce(v any, s map[string]any) any {
	t := schemaType(s)
	switch x := v.(type) {
	case dupList:
		return coerce([]any(x), s)
	case string:
		return coerceString(x, s, t)
	case []any:
		is := itemSchema(s)
		out := make([]any, len(x))
		for i, it := range x {
			out[i] = coerce(it, is)
		}
		return out
	case map[string]any:
		return coerceMap(x, s, t)
	}
	return v
}

func coerceString(x string, s map[string]any, t string) any {
	if t == "string" {
		return x
	}
	tr := strings.TrimSpace(x)
	switch t {
	case "integer":
		if n, ok := parseInteger(tr); ok {
			return n
		}
	case "number":
		if f, ok := parseNumber(tr); ok {
			if n, ok := parseInteger(tr); ok && !strings.ContainsAny(tr, ".eE") {
				return n
			}
			return f
		}
	case "boolean":
		if b, ok := parseBool(tr); ok {
			return b
		}
	case "null":
		if tr == "null" {
			return nil
		}
	case "array":
		if tr == "" {
			return []any{}
		}
		if j, ok := decodeJSON(tr); ok {
			if arr, ok := j.([]any); ok {
				return arr
			}
		}
		return []any{coerce(tr, itemSchema(s))}
	case "object":
		if tr == "" {
			return map[string]any{}
		}
		if j, ok := decodeJSON(tr); ok {
			if o, ok := j.(map[string]any); ok {
				return o
			}
		}
	}
	return tr
}

func coerceMap(x map[string]any, s map[string]any, t string) any {
	if t == "array" {
		is := itemSchema(s)
		if len(x) == 1 {
			if it, ok := x["item"]; ok {
				return coerce(toList(it), s)
			}
		}
		if idx := indexedKeys(x); idx != nil {
			list := make([]any, len(idx))
			for i, k := range idx {
				list[i] = x[k]
			}
			return coerce(list, s)
		}
		return []any{coerce(x, is)}
	}
	if txt, ok := x["#text"]; ok && len(x) == 1 {
		return coerce(txt, s)
	}
	out := make(map[string]any, len(x))
	for k, v := range x {
		out[k] = coerce(v, propSchema(s, k))
	}
	return out
}

func toList(v any) []any {
	switch x := v.(type) {
	case dupList:
		return []any(x)
	case []any:
		return x
	}
	return []any{v}
}

// indexedKeys returns keys "0".."n-1" in order when the map is an indexed tuple.
func indexedKeys(x map[string]any) []string {
	if len(x) == 0 {
		return nil
	}
	keys := make([]string, len(x))
	for i := range keys {
		k := fmt.Sprint(i)
		if _, ok := x[k]; !ok {
			return nil
		}
		keys[i] = k
	}
	return keys
}

// repairAgainstSchema: array-of-object items that arrived as raw strings are
// re-parsed against the item schema.
func repairAgainstSchema(obj map[string]any, schema map[string]any, m *MorphXML) {
	for k, v := range obj {
		ps := propSchema(schema, k)
		switch schemaType(ps) {
		case "array":
			is := itemSchema(ps)
			if arr, ok := v.([]any); ok && schemaType(is) == "object" {
				for i, it := range arr {
					if str, ok := it.(string); ok {
						inner := escapeInvalidLt(normalizeCloseTags(str))
						if o, err := m.parseStrict(inner, is); err == nil {
							arr[i] = o
						}
					} else if im, ok := it.(map[string]any); ok {
						repairAgainstSchema(im, is, m)
					}
				}
			}
		case "object":
			if om, ok := v.(map[string]any); ok {
				repairAgainstSchema(om, ps, m)
			}
		}
	}
}

// ---- formatting / prompt -----------------------------------------------------

func (m *MorphXML) FormatToolCall(name string, input map[string]any) string {
	var b strings.Builder
	b.WriteString("<" + name + ">\n")
	writeXMLFields(&b, input, 1)
	b.WriteString("</" + name + ">")
	return b.String()
}

func writeXMLFields(b *strings.Builder, m map[string]any, depth int) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		writeXMLValue(b, k, m[k], depth)
	}
}

func writeXMLValue(b *strings.Builder, tag string, v any, depth int) {
	ind := strings.Repeat("  ", depth)
	switch x := v.(type) {
	case []any:
		for _, it := range x {
			writeXMLValue(b, tag, it, depth)
		}
	case map[string]any:
		b.WriteString(ind + "<" + tag + ">\n")
		writeXMLFields(b, x, depth+1)
		b.WriteString(ind + "</" + tag + ">\n")
	case nil:
		b.WriteString(ind + "<" + tag + "/>\n")
	case string:
		b.WriteString(ind + "<" + tag + ">" + escapeXMLText(x) + "</" + tag + ">\n")
	default:
		b.WriteString(ind + "<" + tag + ">" + escapeXMLText(fmt.Sprint(x)) + "</" + tag + ">\n")
	}
}

func (m *MorphXML) SystemPrompt(tools []Tool) string {
	return "# Tools\nYou may call one or more functions to assist with the user query.\n\n" +
		"You have access to the following functions:\n<tools>\n" + renderToolList(tools) + "</tools>\n\n" +
		"<rules>\n" +
		"- Use exactly one XML element whose tag name is the function name.\n" +
		"- Put each parameter as a child element.\n" +
		"- Values must follow the schema exactly (numbers, arrays, objects, enums -> copy as-is).\n" +
		"- Do not add or remove functions or parameters.\n" +
		"- Each required parameter must appear once.\n" +
		"- Output nothing before or after the function call.\n" +
		"- It is also possible to call multiple types of functions in one turn or to call a single function multiple times.\n" +
		"</rules>\n\n" +
		"For each function call, output the function name and parameter in the following format:\n" +
		"<example_function_name>\n  <example_parameter_1>value_1</example_parameter_1>\n" +
		"  <example_parameter_2>This is the value for the second parameter\nthat can span\nmultiple lines</example_parameter_2>\n" +
		"</example_function_name>\n"
}
