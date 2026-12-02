package purutoolsparser

import (
	"fmt"
	"strings"
)

// Lenient, schema-aware XML tokenizer used by the MorphXML parser.
//
// Key trick (same idea as the original "placeholder" logic): when the schema
// says an element is a string, its body is captured RAW up to the matching
// close tag, so source code / HTML / JSON inside a string argument never has to
// be valid XML.

type xnode struct {
	name     string
	text     string // for text nodes
	isText   bool
	cdata    bool
	raw      bool // element whose body was captured raw (string-typed)
	children []*xnode
}

type xparser struct {
	src string
	pos int
}

func isNameChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '_' || c == ':' || c == '-' || c == '.'
}

func isNameStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == ':'
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == '\v'
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// readTagName parses a tag name starting at i. Digit-only names (<0>, <1>) are
// accepted to support the indexed-tuple convention.
func readTagName(s string, i int) (string, int) {
	j := i
	for j < len(s) && isNameChar(s[j]) {
		j++
	}
	name := s[i:j]
	if name == "" {
		return "", i
	}
	if !isNameStart(name[0]) && !allDigits(name) {
		return "", i
	}
	return name, j
}

// skipSpecial skips <!-- -->, <![CDATA[ ]]>, <? ?> and <! > at s[lt]. ok=false
// when s[lt] is not one of them. Unterminated constructs consume to EOF.
func skipSpecial(s string, lt int) (end int, ok bool) {
	if lt+1 >= len(s) {
		return 0, false
	}
	switch {
	case strings.HasPrefix(s[lt:], "<!--"):
		if e := strings.Index(s[lt+4:], "-->"); e >= 0 {
			return lt + 4 + e + 3, true
		}
		return len(s), true
	case strings.HasPrefix(s[lt:], "<![CDATA["):
		if e := strings.Index(s[lt+9:], "]]>"); e >= 0 {
			return lt + 9 + e + 3, true
		}
		return len(s), true
	case s[lt+1] == '?':
		if e := strings.Index(s[lt+2:], "?>"); e >= 0 {
			return lt + 2 + e + 2, true
		}
		return len(s), true
	case s[lt+1] == '!':
		if e := strings.IndexByte(s[lt+2:], '>'); e >= 0 {
			return lt + 2 + e + 1, true
		}
		return len(s), true
	}
	return 0, false
}

// findMatchingClose scans from `from` (just after an open tag named `name`) and
// returns the start of the matching </name> and the index after it.
func findMatchingClose(s string, from int, name string) (innerEnd, closeEnd int, ok bool) {
	depth := 1
	i := from
	for i < len(s) {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			return 0, 0, false
		}
		lt += i
		if end, sp := skipSpecial(s, lt); sp {
			i = end
			continue
		}
		if lt+1 >= len(s) {
			return 0, 0, false
		}
		if s[lt+1] == '/' {
			p := lt + 2
			for p < len(s) && isSpace(s[p]) {
				p++
			}
			n, q := readTagName(s, p)
			gt := strings.IndexByte(s[lt:], '>')
			if gt < 0 {
				return 0, 0, false
			}
			end := lt + gt + 1
			if n == name {
				// only a clean </name   > counts
				r := q
				for r < len(s) && isSpace(s[r]) {
					r++
				}
				if r < len(s) && s[r] == '>' {
					depth--
					if depth == 0 {
						return lt, r + 1, true
					}
				}
			}
			i = end
			continue
		}
		if !isNameStart(s[lt+1]) && !(s[lt+1] >= '0' && s[lt+1] <= '9') {
			i = lt + 1 // "a < b": text, not a tag
			continue
		}
		n, q := readTagName(s, lt+1)
		gt := indexTagEnd(s, q)
		if gt < 0 {
			i = lt + 1 // stray '<' without a tag end
			continue
		}
		if n == name {
			r := gt - 1
			for r >= q && isSpace(s[r]) {
				r--
			}
			if !(r >= q && s[r] == '/') {
				depth++
			}
		}
		i = gt + 1
	}
	return 0, 0, false
}

// indexTagEnd finds the '>' that ends a tag starting after its name, ignoring
// '>' inside quoted attribute values.
func indexTagEnd(s string, from int) int {
	var quote byte
	for i := from; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '>' {
			return i
		}
		if c == '<' {
			return -1
		}
	}
	return -1
}

func (p *xparser) parseChildren(schema map[string]any, closeName string) ([]*xnode, error) {
	var nodes []*xnode
	s := p.src
	for {
		if p.pos >= len(s) {
			if closeName != "" {
				return nil, fmt.Errorf("unclosed tag <%s>", closeName)
			}
			return nodes, nil
		}
		lt := strings.IndexByte(s[p.pos:], '<')
		if lt < 0 {
			nodes = append(nodes, &xnode{isText: true, text: unescapeXML(s[p.pos:])})
			p.pos = len(s)
			continue
		}
		lt += p.pos
		if lt > p.pos {
			nodes = append(nodes, &xnode{isText: true, text: unescapeXML(s[p.pos:lt])})
		}
		if strings.HasPrefix(s[lt:], "<![CDATA[") {
			e := strings.Index(s[lt+9:], "]]>")
			if e < 0 {
				return nil, fmt.Errorf("unterminated CDATA")
			}
			nodes = append(nodes, &xnode{isText: true, cdata: true, text: s[lt+9 : lt+9+e]})
			p.pos = lt + 9 + e + 3
			continue
		}
		if end, sp := skipSpecial(s, lt); sp {
			p.pos = end
			continue
		}
		if lt+1 >= len(s) {
			return nil, fmt.Errorf("dangling '<' at end of input")
		}
		if s[lt+1] == '/' {
			q := lt + 2
			for q < len(s) && isSpace(s[q]) {
				q++
			}
			name, r := readTagName(s, q)
			for r < len(s) && isSpace(s[r]) {
				r++
			}
			if r >= len(s) || s[r] != '>' {
				return nil, fmt.Errorf("malformed closing tag")
			}
			if closeName == "" {
				return nil, fmt.Errorf("unexpected closing tag </%s>", name)
			}
			if name != closeName {
				return nil, fmt.Errorf("mismatched closing tag </%s>, expected </%s>", name, closeName)
			}
			p.pos = r + 1
			return nodes, nil
		}
		q := lt + 1
		for q < len(s) && isSpace(s[q]) {
			q++
		}
		name, r := readTagName(s, q)
		if name == "" {
			return nil, fmt.Errorf("invalid tag start at offset %d", lt)
		}
		gt := indexTagEnd(s, r)
		if gt < 0 {
			return nil, fmt.Errorf("unterminated tag <%s", name)
		}
		k := gt - 1
		for k >= r && isSpace(s[k]) {
			k--
		}
		if k >= r && s[k] == '/' { // self-closing
			nodes = append(nodes, &xnode{name: name})
			p.pos = gt + 1
			continue
		}
		sub := propSchema(schema, name)
		if schemaType(sub) == "string" {
			innerEnd, closeEnd, ok := findMatchingClose(s, gt+1, name)
			if !ok {
				return nil, fmt.Errorf("unclosed tag <%s>", name)
			}
			nodes = append(nodes, &xnode{name: name, raw: true, children: []*xnode{{isText: true, text: s[gt+1 : innerEnd]}}})
			p.pos = closeEnd
			continue
		}
		p.pos = gt + 1
		kids, err := p.parseChildren(sub, name)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, &xnode{name: name, children: kids})
	}
}
