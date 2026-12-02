package purutoolsparser

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const goodPuru = `<puru_call name="say"><puru_arg name="message">hi</puru_arg></puru_call>`

func TestEngineFallbackToMorph(t *testing.T) {
	e := NewEngine(testTools())
	r := e.Parse("<say><message>hello</message></say>")
	if len(r.Calls) != 1 || r.Parser != "morphxml" {
		t.Fatalf("%+v", r)
	}
	r = e.Parse(goodPuru)
	if len(r.Calls) != 1 || r.Parser != "puru" {
		t.Fatalf("%+v", r)
	}
}

func TestEnginePlainTextIsSuccess(t *testing.T) {
	e := NewEngine(testTools())
	out, err := e.ParseWithRetry(context.Background(), "Just text.", func(context.Context, RetryRequest) (string, error) {
		t.Fatal("generator must not be called")
		return "", nil
	})
	if err != nil || out.Attempts != 1 {
		t.Fatalf("%v %+v", err, out)
	}
}

func TestEngineRetryThenSuccess(t *testing.T) {
	e := NewEngine(testTools())
	calls := 0
	var fb string
	out, err := e.ParseWithRetry(context.Background(),
		`<puru_call name="sayy"><puru_arg name="message">hi</puru_arg></puru_call>`,
		func(_ context.Context, req RetryRequest) (string, error) {
			calls++
			fb = req.Feedback
			return goodPuru, nil
		})
	if err != nil || calls != 1 || len(out.Result.Calls) != 1 || out.Attempts != 2 {
		t.Fatalf("err=%v calls=%d out=%+v", err, calls, out)
	}
	if !strings.Contains(fb, "unknown tool") || !strings.Contains(fb, `Did you mean "say"`) {
		t.Fatalf("feedback=%q", fb)
	}
}

func TestEngineExhausted(t *testing.T) {
	e := NewEngine(testTools())
	e.MaxRetries = 2
	bad := `<puru_call name="say">`
	n := 0
	out, err := e.ParseWithRetry(context.Background(), bad, func(context.Context, RetryRequest) (string, error) {
		n++
		return bad, nil
	})
	if !IsExhausted(err) || n != 2 || out.Attempts != 3 {
		t.Fatalf("err=%v n=%d attempts=%d", err, n, out.Attempts)
	}
}

func TestEngineRunWithGeneratorErrorsThenOK(t *testing.T) {
	e := NewEngine(testTools())
	i := 0
	out, err := e.Run(context.Background(), func(context.Context, RetryRequest) (string, error) {
		i++
		if i == 1 {
			return "", errors.New("boom")
		}
		return goodPuru, nil
	})
	if err != nil || len(out.Result.Calls) != 1 {
		t.Fatalf("%v %+v", err, out)
	}
}

func TestEngineRequireToolCall(t *testing.T) {
	e := NewEngine(testTools())
	e.RequireToolCall = true
	out, err := e.ParseWithRetry(context.Background(), "no call here", func(_ context.Context, req RetryRequest) (string, error) {
		if !strings.Contains(req.Feedback, "no tool call") {
			t.Errorf("feedback: %q", req.Feedback)
		}
		return goodPuru, nil
	})
	if err != nil || len(out.Result.Calls) != 1 {
		t.Fatalf("%v", err)
	}
}

func TestEnginePartialBatchRetried(t *testing.T) {
	e := NewEngine(testTools())
	mixed := goodPuru + `<puru_call name="nope"></puru_call>`
	r := e.Parse(mixed)
	if !e.Failed(r) {
		t.Fatal("partial batch should fail by default")
	}
	e.AllowPartial = true
	if e.Failed(e.Parse(mixed)) {
		t.Fatal("AllowPartial should accept")
	}
}

func TestEngineContextCancel(t *testing.T) {
	e := NewEngine(testTools())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := e.ParseWithRetry(ctx, `<puru_call name="say">`, func(ctx context.Context, _ RetryRequest) (string, error) {
		return "", ctx.Err()
	})
	if err == nil {
		t.Fatal("expected error")
	}
}
