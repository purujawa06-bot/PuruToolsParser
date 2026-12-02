package purutoolsparser

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// PuruOptions tune the PuruParser. Use DefaultPuruOptions() as a base.
type PuruOptions struct {
	// MaxCalls caps calls accepted from a single response; extra calls are
	// dropped with a warning (guards against runaway generation loops).
	MaxCalls int
	// DropUnknownArgs drops unknown arguments with a warning instead of
	// rejecting the whole call.
	DropUnknownArgs bool
	// AcceptFenced executes calls found inside markdown code fences. Default
	// false: a fenced call is treated as an example, not an instruction.
	AcceptFenced bool
	// DropTextAfterCalls discards prose after the last call. Anything the model
	// writes there was produced without seeing the tool result, so it is
	// ungrounded. Default true.
	DropTextAfterCalls bool
	// DedupeConsecutive drops a call identical to the one right before it.
	DedupeConsecutive bool
}

// DefaultPuruOptions returns the recommended (strict) configuration.
func DefaultPuruOptions() PuruOptions {
	return PuruOptions{MaxCalls: 8, DropTextAfterCalls: true, DedupeConsecutive: true}
}

// Puru is the strict, anti-hallucination protocol:
//
//	<puru_call name="write_file">
//	<puru_arg name="path">main.go</puru_arg>
//	<puru_arg name="content">
//	package main
//	</puru_arg>
//	</puru_call>
//
// Guarantees:
//   - only registered tool names; unknown tools are rejected (never "fixed"),
//     with a did-you-mean hint in the feedback
//   - unknown / duplicate / missing arguments are errors, not guesses
//   - values are converted only by exact rules and then validated against the
//     JSON schema (type, enum, min/max, pattern, required)
//   - arguments are raw text (or CDATA), so code never needs escaping
//   - truncated (unclosed) calls are never executed
//   - calls inside ``` fences are examples, not actions
//   - fabricated <puru_result> blocks are cut off along with everything after
//   - call count cap + consecutive duplicate suppression
type Puru struct{ opts PuruOptions }

// NewPuru builds the parser with DefaultPuruOptions, then applies modifiers.
func NewPuru(mods ...func(*PuruOptions)) *Puru {
	o := DefaultPuruOptions()
	for _, f := range mods {
		f(&o)
	}
	return &Puru{opts: o}
}

func (p *Puru) Name() string { return "puru" }

var (
	puruOpenRe   = regexp.MustCompile(`<puru_call\b`)
	puruHeadRe   = regexp.MustCompile(`^<puru_call((?:\s+[a-zA-Z_]+\s*=\s*(?:"[^"]*"|'[^']*'))*)\s*>`)
	puruArgHead  = regexp.MustCompile(`^<puru_arg((?:\s+[a-zA-Z_]+\s*=\s*(?:"[^"]*"|'[^']*'))*)\s*(/?)>`)
	puruAttrRe   = regexp.MustCompile(`([a-zA-Z_]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	puruResultRe = regexp.MustCompile(`<puru_result\b`)
)

const (
	puruCallClose = "</puru_call>"
	puruArgClose  = "</puru_arg>"
)

func attrs(s string) map[string]string {
	out := map[string]string{}
	for _, m := range puruAttrRe.FindAllStringSubmatch(s, -1) {
		v := m[2]
		if v == "" {
			v = m[3]
		}
		out[m[1]] = v
	}
	return out
}

type span struct{ start, end int }

// fencedSpans finds markdown fenced code blocks.
func fencedSpans(text string) []span {
	var spans []span
	pos := 0
	inFence := false
	var fenceCh byte
	fenceLen := 0
	startOff := 0
	for pos <= len(text) {
		nl := strings.IndexByte(text[pos:], '\n')
		lineEnd := len(text)
		next := len(text) + 1
		if nl >= 0 {
			lineEnd = pos + nl
			next = lineEnd + 1
		}
		line := text[pos:lineEnd]
		trim := strings.TrimLeft(line, " ")
		if len(line)-len(trim) <= 3 && len(trim) >= 3 && (trim[0] == '`' || trim[0] == '~') {
			ch := trim[0]
			n := 0
			for n < len(trim) && trim[n] == ch {
				n++
			}
			if n >= 3 {
				if !inFence {
					if ch != '`' || !strings.Contains(trim[n:], "`") {
						inFence, fenceCh, fenceLen, startOff = true, ch, n, pos
					}
				} else if ch == fenceCh && n >= fenceLen && strings.TrimSpace(trim[n:]) == "" {
					spans = append(spans, span{startOff, lineEnd})
					inFence = false
				}
			}
		}
		pos = next
	}
	if inFence {
		spans = append(spans, span{startOff, len(text)})
	}
	return spans
}

func inSpans(spans []span, i int) bool {
	for _, s := range spans {
		if i >= s.start && i < s.end {
			return true
		}
	}
	return false
}

type puruRaw struct {
	name   string
	id     string
	args   map[string]string
	order  []string
	dup    []string
	start  int
	end    int
	fenced bool
	err    string // structural error
}

// scanCall parses one call starting at text[start] (which begins "<puru_call").
func scanCall(text string, start int) puruRaw {
	rc := puruRaw{start: start, args: map[string]string{}}
	m := puruHeadRe.FindStringSubmatch(text[start:])
	resync := func(msg string) puruRaw {
		rc.err = msg
		if i := strings.Index(text[start:], puruCallClose); i >= 0 {
			rc.end = start + i + len(puruCallClose)
		} else {
			rc.end = len(text)
		}
		return rc
	}
	if m == nil {
		return resync("malformed <puru_call> opening tag")
	}
	a := attrs(m[1])
	rc.name, rc.id = strings.TrimSpace(a["name"]), a["id"]
	if rc.name == "" {
		return resync(`<puru_call> needs a name="..." attribute`)
	}
	pos := start + len(m[0])
	for {
		for pos < len(text) && isSpace(text[pos]) {
			pos++
		}
		if pos >= len(text) {
			rc.err = "unclosed-call"
			rc.end = len(text)
			return rc
		}
		if strings.HasPrefix(text[pos:], puruCallClose) {
			rc.end = pos + len(puruCallClose)
			return rc
		}
		am := puruArgHead.FindStringSubmatch(text[pos:])
		if am == nil {
			// stray content inside the call
			bad := text[pos:]
			if len(bad) > 40 {
				bad = bad[:40]
			}
			return resync(fmt.Sprintf("unexpected content inside call near %q (only <puru_arg> elements are allowed)", bad))
		}
		aa := attrs(am[1])
		argName := strings.TrimSpace(aa["name"])
		if argName == "" {
			return resync(`<puru_arg> needs a name="..." attribute`)
		}
		pos += len(am[0])
		var body string
		if am[2] != "/" {
			rest := text[pos:]
			lead := len(rest) - len(strings.TrimLeft(rest, " \t\r\n"))
			if strings.HasPrefix(rest[lead:], "<![CDATA[") {
				ce := strings.Index(rest[lead+9:], "]]>")
				if ce < 0 {
					rc.err = "unclosed-call"
					rc.end = len(text)
					return rc
				}
				body = rest[lead+9 : lead+9+ce]
				after := lead + 9 + ce + 3
				tail := strings.TrimLeft(rest[after:], " \t\r\n")
				if !strings.HasPrefix(tail, puruArgClose) {
					return resync("CDATA argument must be followed directly by </puru_arg>")
				}
				pos += after + (len(rest[after:]) - len(tail)) + len(puruArgClose)
			} else {
				ci := strings.Index(rest, puruArgClose)
				if ci < 0 {
					rc.err = "unclosed-call"
					rc.end = len(text)
					return rc
				}
				body = trimOneNewline(rest[:ci])
				pos += ci + len(puruArgClose)
			}
		}
		if _, exists := rc.args[argName]; exists {
			rc.dup = append(rc.dup, argName)
		} else {
			rc.order = append(rc.order, argName)
		}
		rc.args[argName] = body
	}
}

func trimOneNewline(s string) string {
	s = strings.TrimPrefix(strings.TrimPrefix(s, "\r"), "\n")
	t := strings.TrimRight(s, " \t")
	if strings.HasSuffix(t, "\n") {
		s = strings.TrimSuffix(strings.TrimSuffix(t, "\n"), "\r")
	}
	return s
}

func (p *Puru) Parse(text string, tools []Tool) *Result {
	res := &Result{Parser: p.Name()}
	cut := len(text)
	if loc := puruResultRe.FindStringIndex(text); loc != nil {
		cut = loc[0]
		res.addIssue(Warning, "fabricated-result", "model wrote a <puru_result> block itself; it and everything after it were discarded", "", text[loc[0]:])
	}
	body := text[:cut]
	fences := fencedSpans(body)

	var raws []puruRaw
	pos := 0
	for {
		loc := puruOpenRe.FindStringIndex(body[pos:])
		if loc == nil {
			break
		}
		s := pos + loc[0]
		rc := scanCall(body, s)
		rc.fenced = inSpans(fences, s)
		raws = append(raws, rc)
		pos = rc.end
		if pos >= len(body) {
			break
		}
	}

	unfenced := 0
	for _, r := range raws {
		if !r.fenced {
			unfenced++
		}
	}

	var accepted []ToolCall
	for _, r := range raws {
		seg := body[r.start:r.end]
		if r.fenced && !p.opts.AcceptFenced {
			if unfenced == 0 {
				res.Attempted = true
				res.addIssue(Error, "fenced-call", "the tool call was placed inside a markdown code fence, so it was not executed; write the <puru_call> block as plain text without ``` fences", r.name, seg)
			} else {
				res.addIssue(Warning, "fenced-call", "a call inside a code fence was ignored", r.name, seg)
			}
			continue
		}
		res.Attempted = true
		call, issues := p.build(r, seg, tools)
		res.Issues = append(res.Issues, issues...)
		if call == nil {
			continue
		}
		if p.opts.DedupeConsecutive && len(accepted) > 0 {
			prev := accepted[len(accepted)-1]
			if prev.Name == call.Name && prev.InputJSON() == call.InputJSON() {
				res.addIssue(Warning, "duplicate-call", "identical consecutive call dropped", call.Name, seg)
				continue
			}
		}
		if p.opts.MaxCalls > 0 && len(accepted) >= p.opts.MaxCalls {
			res.addIssue(Warning, "too-many-calls", fmt.Sprintf("only the first %d calls are accepted per response", p.opts.MaxCalls), call.Name, seg)
			continue
		}
		accepted = append(accepted, *call)
	}

	// Build segments: text between accepted calls; calls in order.
	cur := 0
	lastEnd := -1
	for i := range accepted {
		c := accepted[i]
		if c.Start > cur {
			if t := body[cur:c.Start]; strings.TrimSpace(t) != "" {
				res.Segments = append(res.Segments, Segment{Kind: SegmentText, Text: t})
			}
		}
		cc := c
		res.Segments = append(res.Segments, Segment{Kind: SegmentToolCall, Call: &cc})
		cur = c.End
		lastEnd = c.End
	}
	if cur < len(body) {
		t := body[cur:]
		if lastEnd >= 0 && p.opts.DropTextAfterCalls {
			if strings.TrimSpace(t) != "" {
				res.addIssue(Warning, "text-after-call", "text after the last tool call was discarded (it was written without the tool result)", "", t)
			}
		} else if strings.TrimSpace(t) != "" {
			res.Segments = append(res.Segments, Segment{Kind: SegmentText, Text: t})
		}
	}
	res.Calls = accepted
	return res
}

func (p *Puru) build(r puruRaw, seg string, tools []Tool) (*ToolCall, []Issue) {
	var issues []Issue
	fail := func(code, msg string) (*ToolCall, []Issue) {
		issues = append(issues, Issue{Severity: Error, Code: code, Message: msg, Tool: r.name, Raw: truncate(seg, 400)})
		return nil, issues
	}
	if r.err == "unclosed-call" {
		return fail("unclosed-call", "the call was never closed with </puru_call> (output truncated?); it was not executed")
	}
	if r.err != "" {
		return fail("malformed-call", r.err)
	}
	if len(r.dup) > 0 {
		return fail("duplicate-arg", fmt.Sprintf("argument(s) given more than once: %s", strings.Join(uniq(r.dup), ", ")))
	}
	tool, ok := findTool(tools, r.name)
	if !ok {
		msg := fmt.Sprintf("unknown tool %q. Available tools: %s.", r.name, toolNames(tools))
		if s := suggest(r.name, tools); s != "" {
			msg += fmt.Sprintf(" Did you mean %q?", s)
		}
		return fail("unknown-tool", msg)
	}
	schema := unwrapSchema(tool.Schema)
	raw := map[string]any{}
	props := asMap(schema["properties"])
	for _, k := range r.order {
		v := r.args[k]
		if ps := asMap(props[k]); ps != nil && schemaType(ps) != "string" && schemaType(ps) != "" {
			raw[k] = strings.TrimSpace(v)
		} else {
			raw[k] = v
		}
	}
	if p.opts.DropUnknownArgs && props != nil {
		for k := range raw {
			if props[k] == nil && schema["additionalProperties"] != true && asMap(schema["additionalProperties"]) == nil {
				delete(raw, k)
				issues = append(issues, Issue{Severity: Warning, Code: "unknown-arg-dropped", Message: fmt.Sprintf("unknown argument %q dropped", k), Tool: r.name})
			}
		}
	}
	var out map[string]any
	if schema == nil {
		out = raw
	} else {
		var errs []string
		out, errs = validateObject(raw, schema, "args", !p.opts.DropUnknownArgs)
		if len(errs) > 0 {
			return fail("invalid-args", strings.Join(errs, "; "))
		}
	}
	id := r.id
	if id == "" {
		id = newCallID()
	}
	return &ToolCall{ID: id, Name: r.name, Input: out, Raw: seg, Parser: p.Name(), Start: r.start, End: r.end}, issues
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func toolNames(tools []Tool) string {
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// suggest returns the closest registered tool name (hint only, never applied).
func suggest(name string, tools []Tool) string {
	best, bestD := "", 1<<30
	for _, t := range tools {
		d := levenshtein(strings.ToLower(name), strings.ToLower(t.Name))
		if d < bestD {
			best, bestD = t.Name, d
		}
	}
	if bestD <= 2 || (best != "" && bestD <= len(best)/3) {
		return best
	}
	return ""
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

func (p *Puru) FormatToolCall(name string, input map[string]any) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<puru_call name=%q>\n", name)
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var val string
		switch x := input[k].(type) {
		case string:
			val = x
		default:
			j, _ := json.Marshal(x)
			val = string(j)
		}
		if strings.Contains(val, puruArgClose) {
			val = "<![CDATA[" + val + "]]>"
			fmt.Fprintf(&b, "<puru_arg name=%q>%s</puru_arg>\n", k, val)
			continue
		}
		if strings.Contains(val, "\n") {
			fmt.Fprintf(&b, "<puru_arg name=%q>\n%s\n</puru_arg>\n", k, val)
		} else {
			fmt.Fprintf(&b, "<puru_arg name=%q>%s</puru_arg>\n", k, val)
		}
	}
	b.WriteString("</puru_call>")
	return b.String()
}

func (p *Puru) SystemPrompt(tools []Tool) string {
	return "# Tool use\n" +
		"You can act by calling the tools below. Use ONLY these tools, with ONLY the listed arguments.\n\n" +
		"<tools>\n" + renderToolList(tools) + "</tools>\n\n" +
		"## Call format\n" +
		"<puru_call name=\"tool_name\">\n" +
		"<puru_arg name=\"argument_name\">value</puru_arg>\n" +
		"<puru_arg name=\"multi_line_argument\">\n" +
		"first line\nsecond line\n" +
		"</puru_arg>\n" +
		"</puru_call>\n\n" +
		"## Rules\n" +
		"1. Write the call as plain text. Never put it inside a ``` code fence.\n" +
		"2. Argument bodies are raw text: do NOT escape quotes, < or &. Arrays/objects are written as JSON. Booleans are true/false.\n" +
		"3. If an argument body contains the text </puru_arg>, wrap the body in <![CDATA[ ... ]]>.\n" +
		"4. Never invent tools or arguments. Give every required argument exactly once. Omit optional arguments you do not need.\n" +
		"5. After a call, STOP. The system will run it and reply with a <puru_result> block. Never write <puru_result> yourself and never guess a result.\n" +
		"6. If no tool is needed, answer in normal text with no <puru_call>.\n" +
		"7. If you receive an error about a previous call, fix exactly what it says and resend the call.\n"
}

// FormatResult renders a tool result block to send back to the model.
func (p *Puru) FormatResult(callID, name, content string, isError bool) string {
	status := "ok"
	if isError {
		status = "error"
	}
	return fmt.Sprintf("<puru_result id=%q name=%q status=%q>\n%s\n</puru_result>", callID, name, status, content)
}
