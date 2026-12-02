package purutoolsparser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Generator asks the model for a (new) response. The Engine calls it for every
// retry. Attempt is 1 for the first retry. Feedback is a ready-to-send message
// that explains what was wrong; append it to your conversation as a user
// message (or use Issues to build your own).
type Generator func(ctx context.Context, req RetryRequest) (string, error)

// RetryRequest is handed to the Generator on each retry.
type RetryRequest struct {
	Attempt        int
	Feedback       string
	PreviousOutput string
	Issues         []Issue
}

// Attempt records one parse round.
type Attempt struct {
	Index  int
	Output string
	Result *Result
	Err    error // generator error, if any
}

// Outcome is the final result of ParseWithRetry / Run.
type Outcome struct {
	Result   *Result
	Attempts int
	History  []Attempt
}

// ExhaustedError is returned when every attempt failed. Outcome still holds the
// best result so callers can degrade gracefully.
type ExhaustedError struct {
	Attempts int
	Issues   []Issue
}

func (e *ExhaustedError) Error() string {
	msgs := make([]string, 0, len(e.Issues))
	for _, i := range e.Issues {
		msgs = append(msgs, i.String())
	}
	return fmt.Sprintf("tool call parsing failed after %d attempt(s): %s", e.Attempts, strings.Join(msgs, " | "))
}

// Engine = parser chain + global retry. Safe for concurrent use as long as its
// fields are not mutated while in use.
type Engine struct {
	Tools   []Tool
	Parsers []Parser // tried in order; the first one is also used for prompts/formatting

	// MaxRetries is the number of re-generations after the first failure
	// (default 2 -> up to 3 attempts in total).
	MaxRetries int
	// Backoff returns the wait before retry n (n starts at 1). Default: none.
	Backoff func(attempt int) time.Duration
	// RequireToolCall treats a plain-text answer as a failure.
	RequireToolCall bool
	// AllowPartial accepts a response where some calls are valid and others
	// are not. Default false: a batch with any error is retried as a whole,
	// because dependent calls must not run half-way.
	AllowPartial bool
	// FeedbackBuilder overrides the default retry message.
	FeedbackBuilder func(issues []Issue, tools []Tool, attempt int) string
	// OnAttempt is called after every round (logging / metrics).
	OnAttempt func(Attempt)
}

// NewEngine returns an Engine with the recommended chain: Puru first, then
// MorphXML as a fallback for models that ignore the Puru format.
func NewEngine(tools []Tool, parsers ...Parser) *Engine {
	if len(parsers) == 0 {
		parsers = []Parser{NewPuru(), NewMorphXML()}
	}
	return &Engine{Tools: tools, Parsers: parsers, MaxRetries: 2}
}

// SystemPrompt teaches the model the primary (first) parser's protocol.
func (e *Engine) SystemPrompt() string {
	if len(e.Parsers) == 0 {
		return ""
	}
	return e.Parsers[0].SystemPrompt(e.Tools)
}

// FormatToolCall renders a call in the primary protocol.
func (e *Engine) FormatToolCall(name string, input map[string]any) string {
	if len(e.Parsers) == 0 {
		return ""
	}
	return e.Parsers[0].FormatToolCall(name, input)
}

// Parse runs the chain once (no retry). A parser that yields calls without
// errors wins immediately; otherwise the best-scoring result is returned
// (ties go to the earlier parser).
func (e *Engine) Parse(text string) *Result {
	var best *Result
	bestScore := -1 << 30
	for _, p := range e.Parsers {
		r := p.Parse(text, e.Tools)
		if len(r.Calls) > 0 && !r.HasErrors() {
			return r
		}
		// A parser that recognised an (invalid) attempt outranks one that saw
		// plain text, otherwise a failed call would be mistaken for an answer.
		score := len(r.Calls)*10 - len(r.Errors())*5
		if r.Attempted {
			score += 1000
		}
		if score > bestScore {
			best, bestScore = r, score
		}
	}
	if best == nil {
		return &Result{Segments: []Segment{{Kind: SegmentText, Text: text}}}
	}
	return best
}

// Failed reports whether a result must trigger a retry.
func (e *Engine) Failed(r *Result) bool { return !e.accept(r) }

func (e *Engine) accept(r *Result) bool {
	if r.HasErrors() {
		return e.AllowPartial && len(r.Calls) > 0
	}
	if e.RequireToolCall && len(r.Calls) == 0 {
		return false
	}
	return true
}

// ParseWithRetry parses `initial`; on failure it asks gen for corrected output
// until the result is acceptable or the retry budget is spent. If initial is
// empty, gen is called first with an empty feedback.
func (e *Engine) ParseWithRetry(ctx context.Context, initial string, gen Generator) (*Outcome, error) {
	maxRetries := e.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	out := &Outcome{}
	text := initial
	var best *Result
	bestScore := -1 << 30
	var lastIssues []Issue
	prevText := ""

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 || text == "" {
			if gen == nil {
				break
			}
			if attempt > 0 {
				if e.Backoff != nil {
					if err := sleepCtx(ctx, e.Backoff(attempt)); err != nil {
						return out, err
					}
				}
			}
			req := RetryRequest{Attempt: attempt, PreviousOutput: text, Issues: lastIssues}
			if attempt > 0 {
				req.Feedback = e.feedback(lastIssues, attempt, text == prevText)
			}
			prevText = text
			var err error
			text, err = gen(ctx, req)
			if err != nil {
				rec := Attempt{Index: attempt, Err: err}
				out.History = append(out.History, rec)
				out.Attempts++
				if e.OnAttempt != nil {
					e.OnAttempt(rec)
				}
				if ctx.Err() != nil {
					return out, ctx.Err()
				}
				lastIssues = []Issue{{Severity: Error, Code: "generator-error", Message: err.Error()}}
				continue
			}
		}
		r := e.Parse(text)
		rec := Attempt{Index: attempt, Output: text, Result: r}
		out.History = append(out.History, rec)
		out.Attempts++
		if e.OnAttempt != nil {
			e.OnAttempt(rec)
		}
		if !e.Failed(r) {
			out.Result = r
			return out, nil
		}
		lastIssues = r.Errors()
		if len(lastIssues) == 0 && e.RequireToolCall {
			lastIssues = []Issue{{Severity: Error, Code: "no-tool-call", Message: "no tool call was found in your reply"}}
		}
		if s := len(r.Calls)*10 - len(r.Errors()); s > bestScore {
			best, bestScore = r, s
		}
	}
	out.Result = best
	return out, &ExhaustedError{Attempts: out.Attempts, Issues: lastIssues}
}

// Run is ParseWithRetry without an initial text: gen produces every attempt.
func (e *Engine) Run(ctx context.Context, gen Generator) (*Outcome, error) {
	return e.ParseWithRetry(ctx, "", gen)
}

// RetryFeedback exposes the default feedback text for callers that drive the
// loop themselves.
func (e *Engine) RetryFeedback(issues []Issue, attempt int) string {
	return e.feedback(issues, attempt, false)
}

func (e *Engine) feedback(issues []Issue, attempt int, repeated bool) string {
	if e.FeedbackBuilder != nil {
		return e.FeedbackBuilder(issues, e.Tools, attempt)
	}
	var b strings.Builder
	b.WriteString("Your previous reply contained a tool call that could not be used, so NOTHING was executed.\n\nProblems:\n")
	for _, i := range issues {
		b.WriteString("- ")
		if i.Tool != "" {
			b.WriteString("[" + i.Tool + "] ")
		}
		b.WriteString(i.Message + "\n")
	}
	b.WriteString("\nAvailable tools: " + toolNames(e.Tools) + ".\n")
	b.WriteString("Resend the corrected tool call now, in the exact required format, using only the listed tools and arguments. ")
	b.WriteString("Do not apologise or explain; do not repeat calls that were already valid.")
	if repeated {
		b.WriteString("\nYour last two replies were identical: change the call so that it fixes the problems above.")
	}
	return b.String()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// IsExhausted reports whether err is an *ExhaustedError.
func IsExhausted(err error) bool {
	var ex *ExhaustedError
	return errors.As(err, &ex)
}
