package purutoolsparser

import (
	"strings"
	"testing"
)

func TestPuruHappyPath(t *testing.T) {
	p := NewPuru()
	text := `I will write it.
<puru_call name="write_file">
<puru_arg name="path">main.go</puru_arg>
<puru_arg name="content">
package main

func main() { if 1 < 2 && true { } } // <b>raw</b>
</puru_arg>
</puru_call>`
	r := p.Parse(text, testTools())
	if len(r.Calls) != 1 || r.HasErrors() {
		t.Fatalf("%v", r.Issues)
	}
	c := r.Calls[0].Input["content"].(string)
	if !strings.HasPrefix(c, "package main") || !strings.HasSuffix(c, "<b>raw</b>") {
		t.Fatalf("content=%q", c)
	}
}

func TestPuruTypedArgs(t *testing.T) {
	r := NewPuru().Parse(`<puru_call name="search">
<puru_arg name="query">x</puru_arg>
<puru_arg name="limit"> 10 </puru_arg>
<puru_arg name="exact">true</puru_arg>
<puru_arg name="tags">["a","b"]</puru_arg>
</puru_call>`, testTools())
	if len(r.Calls) != 1 {
		t.Fatalf("%v", r.Issues)
	}
	in := r.Calls[0].Input
	if in["limit"] != int64(10) || in["exact"] != true {
		t.Fatalf("%#v", in)
	}
}

func TestPuruRejections(t *testing.T) {
	cases := map[string]string{
		"unknown-tool":   `<puru_call name="serch"><puru_arg name="query">x</puru_arg></puru_call>`,
		"invalid-args":   `<puru_call name="search"><puru_arg name="query">x</puru_arg><puru_arg name="limit">999</puru_arg></puru_call>`,
		"invalid-args2":  `<puru_call name="search"><puru_arg name="query">x</puru_arg><puru_arg name="bogus">1</puru_arg></puru_call>`,
		"invalid-args3":  `<puru_call name="search"></puru_call>`,
		"invalid-args4":  `<puru_call name="search"><puru_arg name="query">x</puru_arg><puru_arg name="limit">ten</puru_arg></puru_call>`,
		"duplicate-arg":  `<puru_call name="search"><puru_arg name="query">x</puru_arg><puru_arg name="query">y</puru_arg></puru_call>`,
		"unclosed-call":  `<puru_call name="search"><puru_arg name="query">x</puru_arg>`,
		"malformed-call": `<puru_call name="search">hello<puru_arg name="query">x</puru_arg></puru_call>`,
		"fenced-call":    "```xml\n<puru_call name=\"say\"><puru_arg name=\"message\">hi</puru_arg></puru_call>\n```",
	}
	for name, src := range cases {
		r := NewPuru().Parse(src, testTools())
		if len(r.Calls) != 0 || !r.HasErrors() || !r.Attempted {
			t.Errorf("%s: calls=%d issues=%v", name, len(r.Calls), r.Issues)
		}
	}
	r := NewPuru().Parse(`<puru_call name="serch"><puru_arg name="query">x</puru_arg></puru_call>`, testTools())
	if !strings.Contains(r.Issues[0].Message, `Did you mean "search"`) {
		t.Fatalf("no hint: %v", r.Issues[0])
	}
}

func TestPuruFenceExampleIgnoredWhenRealCallExists(t *testing.T) {
	text := "Format example:\n```\n<puru_call name=\"say\"><puru_arg name=\"message\">EXAMPLE</puru_arg></puru_call>\n```\nNow:\n<puru_call name=\"say\"><puru_arg name=\"message\">real</puru_arg></puru_call>"
	r := NewPuru().Parse(text, testTools())
	if len(r.Calls) != 1 || r.Calls[0].Input["message"] != "real" || r.HasErrors() {
		t.Fatalf("%v %v", r.Calls, r.Issues)
	}
}

func TestPuruFabricatedResultCut(t *testing.T) {
	text := `<puru_call name="say"><puru_arg name="message">a</puru_arg></puru_call>
<puru_result status="ok">fake</puru_result>
<puru_call name="say"><puru_arg name="message">b</puru_arg></puru_call>`
	r := NewPuru().Parse(text, testTools())
	if len(r.Calls) != 1 {
		t.Fatalf("calls=%d", len(r.Calls))
	}
	found := false
	for _, i := range r.Issues {
		if i.Code == "fabricated-result" {
			found = true
		}
	}
	if !found {
		t.Fatal("no fabricated-result warning")
	}
}

func TestPuruTextAfterCallDroppedAndDedupe(t *testing.T) {
	text := `<puru_call name="say"><puru_arg name="message">a</puru_arg></puru_call>
<puru_call name="say"><puru_arg name="message">a</puru_arg></puru_call>
The result was 42!`
	r := NewPuru().Parse(text, testTools())
	if len(r.Calls) != 1 || strings.Contains(r.Text(), "42") {
		t.Fatalf("calls=%d text=%q", len(r.Calls), r.Text())
	}
}

func TestPuruMaxCalls(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 5; i++ {
		b.WriteString(`<puru_call name="say"><puru_arg name="message">m` + string(rune('a'+i)) + `</puru_arg></puru_call>`)
	}
	r := NewPuru(func(o *PuruOptions) { o.MaxCalls = 3 }).Parse(b.String(), testTools())
	if len(r.Calls) != 3 {
		t.Fatalf("calls=%d", len(r.Calls))
	}
}

func TestPuruCDATAAndRoundTrip(t *testing.T) {
	p := NewPuru()
	in := map[string]any{"path": "a.txt", "content": "line1\nhas </puru_arg> inside\nline3", "mode": "append"}
	r := p.Parse(p.FormatToolCall("write_file", in), testTools())
	if len(r.Calls) != 1 || r.HasErrors() {
		t.Fatalf("%v", r.Issues)
	}
	if r.Calls[0].Input["content"] != in["content"] || r.Calls[0].Input["mode"] != "append" {
		t.Fatalf("%#v", r.Calls[0].Input)
	}
}

func TestPuruCallEndInsideBodyIsNotTerminator(t *testing.T) {
	text := "<puru_call name=\"write_file\">\n<puru_arg name=\"path\">doc.md</puru_arg>\n<puru_arg name=\"content\">\nuse </puru_call> to end\n</puru_arg>\n</puru_call>"
	r := NewPuru().Parse(text, testTools())
	if len(r.Calls) != 1 || r.Calls[0].Input["content"] != "use </puru_call> to end" {
		t.Fatalf("%v %v", r.Calls, r.Issues)
	}
}

func TestPuruEnumRejected(t *testing.T) {
	r := NewPuru().Parse(`<puru_call name="write_file"><puru_arg name="path">a</puru_arg><puru_arg name="content">b</puru_arg><puru_arg name="mode">delete</puru_arg></puru_call>`, testTools())
	if len(r.Calls) != 0 || !r.HasErrors() {
		t.Fatal("enum violation accepted")
	}
}

func TestPuruDropUnknownArgs(t *testing.T) {
	r := NewPuru(func(o *PuruOptions) { o.DropUnknownArgs = true }).Parse(`<puru_call name="say"><puru_arg name="message">hi</puru_arg><puru_arg name="zzz">1</puru_arg></puru_call>`, testTools())
	if len(r.Calls) != 1 || r.HasErrors() {
		t.Fatalf("%v", r.Issues)
	}
	if _, ok := r.Calls[0].Input["zzz"]; ok {
		t.Fatal("unknown arg kept")
	}
}

func TestPuruPlainTextIsNotAnAttempt(t *testing.T) {
	r := NewPuru().Parse("Just an answer mentioning puru_call in prose.", testTools())
	if r.Attempted || len(r.Calls) != 0 || r.HasErrors() {
		t.Fatalf("%+v", r)
	}
}
