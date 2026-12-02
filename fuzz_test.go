package purutoolsparser

import "testing"

func FuzzParsersNeverPanic(f *testing.F) {
	seeds := []string{
		"<say><message>x</message></say>",
		`<puru_call name="say"><puru_arg name="message">x</puru_arg></puru_call>`,
		"<search><tags><0>a</0></tags>", "<<<>>>", "<![CDATA[", "<say", "</say>", "```\n<puru_call", "<puru_arg",
		"<write_file><path>a</path><content><a></content></write_file>",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	e := NewEngine(testTools())
	f.Fuzz(func(t *testing.T, s string) {
		r := e.Parse(s)
		for _, c := range r.Calls {
			_ = c.InputJSON()
		}
	})
}
