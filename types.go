// Package purutoolsparser parses tool calls out of raw LLM text for models
// that have no native function-calling support. It is dependency-free and
// framework-agnostic: feed it the model's text and your tool list, get back
// validated tool calls.
//
// Parsers:
//
//	MorphXML  – XML protocol (<tool><arg>value</arg></tool>), schema-aware,
//	            with repair heuristics (port of the morphXml protocol).
//	Puru      – strict, anti-hallucination protocol with full validation.
//
// Engine chains parsers and implements the global "parse failed -> try again"
// loop.
package purutoolsparser

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
)

// Tool describes a callable tool. Schema is a JSON Schema object
// ({"type":"object","properties":{...},"required":[...]}).
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
}

// ToolCall is one parsed (and, depending on the parser, validated) call.
type ToolCall struct {
	ID     string
	Name   string
	Input  map[string]any
	Raw    string // exact source text of the call
	Parser string // which parser produced it
	Start  int    // byte offsets into the parsed text
	End    int
}

// InputJSON returns the arguments as a JSON string.
func (c ToolCall) InputJSON() string {
	b, err := json.Marshal(c.Input)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// SegmentKind distinguishes plain text from tool calls in Result.Segments.
type SegmentKind int

const (
	SegmentText SegmentKind = iota
	SegmentToolCall
)

// Segment is an ordered piece of the model output.
type Segment struct {
	Kind SegmentKind
	Text string
	Call *ToolCall
}

// Severity of an Issue.
type Severity int

const (
	Warning Severity = iota
	Error
)

func (s Severity) String() string {
	if s == Error {
		return "error"
	}
	return "warning"
}

// Issue is a diagnostic produced while parsing. Errors mean a call was
// rejected (or looked like a call but could not be used).
type Issue struct {
	Severity Severity
	Code     string
	Message  string
	Tool     string
	Raw      string
}

func (i Issue) String() string {
	if i.Tool != "" {
		return fmt.Sprintf("[%s] %s (%s): %s", i.Severity, i.Code, i.Tool, i.Message)
	}
	return fmt.Sprintf("[%s] %s: %s", i.Severity, i.Code, i.Message)
}

// Result is the outcome of parsing one model response.
type Result struct {
	Parser   string
	Segments []Segment
	Calls    []ToolCall
	Issues   []Issue
	// Attempted is true when the text contained something that looked like a
	// tool call for this parser (even if it was invalid).
	Attempted bool
}

// Text returns the plain text with tool calls removed.
func (r *Result) Text() string {
	var b strings.Builder
	for _, s := range r.Segments {
		if s.Kind == SegmentText {
			b.WriteString(s.Text)
		}
	}
	return strings.TrimSpace(b.String())
}

// HasErrors reports whether any Error-level issue exists.
func (r *Result) HasErrors() bool {
	for _, i := range r.Issues {
		if i.Severity == Error {
			return true
		}
	}
	return false
}

// Errors returns only the Error-level issues.
func (r *Result) Errors() []Issue {
	var out []Issue
	for _, i := range r.Issues {
		if i.Severity == Error {
			out = append(out, i)
		}
	}
	return out
}

func (r *Result) addIssue(sev Severity, code, msg, tool, raw string) {
	r.Issues = append(r.Issues, Issue{Severity: sev, Code: code, Message: msg, Tool: tool, Raw: truncate(raw, 400)})
}

// Parser is implemented by every protocol.
type Parser interface {
	Name() string
	// Parse never panics and never returns nil.
	Parse(text string, tools []Tool) *Result
	// FormatToolCall renders a call in this protocol (useful for replaying
	// history to a model that has no native tool role).
	FormatToolCall(name string, input map[string]any) string
	// SystemPrompt returns instructions to teach a model this protocol.
	SystemPrompt(tools []Tool) string
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func findTool(tools []Tool, name string) (Tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

var idCounter atomic.Uint64

func newCallID() string {
	return fmt.Sprintf("call_%d", idCounter.Add(1))
}
