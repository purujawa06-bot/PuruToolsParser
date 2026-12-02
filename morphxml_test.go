package purutoolsparser

import (
	"reflect"
	"strings"
	"testing"
)

func TestMorphBasicCoercion(t *testing.T) {
	m := NewMorphXML()
	r := m.Parse(`Sure.
<search>
  <query>go parsers</query>
  <limit>5</limit>
  <exact>true</exact>
  <tags><item>a</item><item>b</item></tags>
  <opts><depth>2.5</depth></opts>
</search>
done`, testTools())
	if len(r.Calls) != 1 || r.HasErrors() {
		t.Fatalf("calls=%d issues=%v", len(r.Calls), r.Issues)
	}
	in := r.Calls[0].Input
	want := map[string]any{"query": "go parsers", "limit": int64(5), "exact": true,
		"tags": []any{"a", "b"}, "opts": map[string]any{"depth": 2.5}}
	if !reflect.DeepEqual(in, want) {
		t.Fatalf("got %#v", in)
	}
	if !strings.Contains(r.Text(), "Sure.") || !strings.Contains(r.Text(), "done") {
		t.Fatalf("text lost: %q", r.Text())
	}
}

func TestMorphRawStringWithCode(t *testing.T) {
	m := NewMorphXML()
	src := "<write_file>\n<path>a.html</path>\n<content>\n<div class=\"x\">if a < b && c</div>\n<p>unclosed\n</content>\n</write_file>"
	r := m.Parse(src, testTools())
	if len(r.Calls) != 1 {
		t.Fatalf("issues=%v", r.Issues)
	}
	got := r.Calls[0].Input["content"].(string)
	if got != "<div class=\"x\">if a < b && c</div>\n<p>unclosed" {
		t.Fatalf("content=%q", got)
	}
}

func TestMorphCDATA(t *testing.T) {
	r := NewMorphXML().Parse("<write_file><path>x</path><content><![CDATA[a</content>b]]></content></write_file>", testTools())
	if len(r.Calls) != 1 || r.Calls[0].Input["content"] != "a</content>b" {
		t.Fatalf("%v %v", r.Calls, r.Issues)
	}
}

func TestMorphRepairMalformedClose(t *testing.T) {
	r := NewMorphXML().Parse("<search><query>x</ query><limit>3</limit></search>", testTools())
	if len(r.Calls) != 1 || r.Calls[0].Input["limit"] != int64(3) {
		t.Fatalf("%v", r.Issues)
	}
}

func TestMorphRepairBalance(t *testing.T) {
	r := NewMorphXML().Parse("<search><limit>3<query>x</query></search>", testTools())
	if len(r.Calls) != 1 {
		t.Fatalf("%v", r.Issues)
	}
}

func TestMorphDuplicateStringRejected(t *testing.T) {
	r := NewMorphXML().Parse("<search><query>a</query><query>b</query></search>", testTools())
	if len(r.Calls) != 0 || !r.HasErrors() {
		t.Fatalf("expected duplicate error, got %v", r.Calls)
	}
	r = NewMorphXML(func(o *MorphXMLOptions) { o.Duplicates = DuplicateLast }).Parse("<search><query>a</query><query>b</query></search>", testTools())
	if len(r.Calls) != 1 || r.Calls[0].Input["query"] != "b" {
		t.Fatalf("%v", r.Issues)
	}
}

func TestMorphSelfClosingAndPlainBody(t *testing.T) {
	r := NewMorphXML().Parse("<say>hello &amp; bye</say> <search/>", testTools())
	if len(r.Calls) != 2 {
		t.Fatalf("calls=%d %v", len(r.Calls), r.Issues)
	}
	if r.Calls[0].Input["message"] != "hello & bye" {
		t.Fatalf("%v", r.Calls[0].Input)
	}
}

func TestMorphUnclosedIsAttempt(t *testing.T) {
	r := NewMorphXML().Parse("<search><query>hi</query>", testTools())
	if !r.Attempted || !r.HasErrors() || len(r.Calls) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestMorphNestedToolTagInsideArgNotDuplicated(t *testing.T) {
	r := NewMorphXML().Parse("<write_file><path>a</path><content>use <search>x</search> here</content></write_file>", testTools())
	if len(r.Calls) != 1 || r.Calls[0].Name != "write_file" {
		t.Fatalf("%v", r.Calls)
	}
}

func TestMorphIndexedTupleAndWrapperRoot(t *testing.T) {
	r := NewMorphXML().Parse("<search><query>q</query><tags><0>a</0><1>b</1></tags></search>", testTools())
	if len(r.Calls) != 1 || !reflect.DeepEqual(r.Calls[0].Input["tags"], []any{"a", "b"}) {
		t.Fatalf("%v %v", r.Calls, r.Issues)
	}
	r = NewMorphXML().Parse("<search><arguments><query>q</query></arguments></search>", testTools())
	if len(r.Calls) != 1 || r.Calls[0].Input["query"] != "q" {
		t.Fatalf("%v %v", r.Calls, r.Issues)
	}
}

func TestMorphRoundTrip(t *testing.T) {
	m := NewMorphXML()
	in := map[string]any{"query": "a < b & c", "limit": int64(7), "tags": []any{"x", "y"}}
	out := m.Parse(m.FormatToolCall("search", in), testTools())
	if len(out.Calls) != 1 || !reflect.DeepEqual(out.Calls[0].Input, in) {
		t.Fatalf("%#v %v", out.Calls, out.Issues)
	}
}

func TestMorphValidateOption(t *testing.T) {
	m := NewMorphXML(func(o *MorphXMLOptions) { o.Validate = true })
	r := m.Parse("<search><limit>500</limit></search>", testTools())
	if len(r.Calls) != 0 || !r.HasErrors() {
		t.Fatalf("expected validation errors: %v", r.Issues)
	}
}
