package tools

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// dropped are elements whose content is never text for a reader.
var dropped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Svg: true,
	atom.Iframe: true, atom.Object: true, atom.Canvas: true, atom.Select: true,
}

// void are elements that never have an end tag.
var void = map[atom.Atom]bool{
	atom.Area: true, atom.Base: true, atom.Br: true, atom.Col: true, atom.Embed: true, atom.Hr: true, atom.Img: true,
	atom.Input: true, atom.Link: true, atom.Meta: true, atom.Source: true, atom.Track: true, atom.Wbr: true,
}

// blocks are elements that start a new line.
var blocks = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Br: true, atom.Li: true, atom.Tr: true, atom.H1: true, atom.H2: true,
	atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true, atom.Section: true, atom.Article: true,
	atom.Header: true, atom.Footer: true, atom.Nav: true, atom.Main: true, atom.Aside: true, atom.Blockquote: true,
	atom.Pre: true, atom.Ul: true, atom.Ol: true, atom.Table: true, atom.Hr: true, atom.Dt: true, atom.Dd: true,
	atom.Figcaption: true, atom.Form: true, atom.Td: true, atom.Th: true,
}

// htmlText returns a page's title and readable text, one block per line.
func htmlText(page []byte) (string, string) {
	z := html.NewTokenizer(bytes.NewReader(page))
	var title, text strings.Builder
	inTitle := false
	var skipName string
	depth := 0
	for {
		token := z.Next()
		switch token {
		case html.ErrorToken:
			return strings.TrimSpace(collapse(title.String())), tidy(text.String())
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			if depth > 0 {
				if token == html.StartTagToken && string(name) == skipName && !void[atom.Lookup(name)] {
					depth++
				}
				continue
			}
			a := atom.Lookup(name)
			if a == atom.Title {
				inTitle = token == html.StartTagToken
				continue
			}
			if dropped[a] || (hasAttr && hidden(z)) {
				if token == html.StartTagToken && !void[a] {
					skipName, depth = string(name), 1
				}
				continue
			}
			if blocks[a] {
				text.WriteString("\n")
			}
			if a == atom.Li {
				text.WriteString("• ")
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if depth > 0 {
				if string(name) == skipName {
					depth--
				}
				continue
			}
			a := atom.Lookup(name)
			if a == atom.Title {
				inTitle = false
				continue
			}
			if blocks[a] {
				text.WriteString("\n")
			}
		case html.TextToken:
			switch {
			case inTitle:
				title.Write(z.Text())
			case depth == 0:
				text.WriteString(collapse(string(z.Text())))
			}
		}
	}
}

// hidden reports whether the current tag is hidden from readers.
func hidden(z *html.Tokenizer) bool {
	for {
		key, value, more := z.TagAttr()
		k := string(key)
		if k == "hidden" || (k == "aria-hidden" && string(value) == "true") ||
			(k == "style" && strings.Contains(strings.ReplaceAll(string(value), " ", ""), "display:none")) {
			return true
		}
		if !more {
			return false
		}
	}
}

// collapse turns runs of spaces and line breaks into one space.
func collapse(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		if s != "" {
			return " "
		}
		return ""
	}
	out := strings.Join(fields, " ")
	if strings.TrimLeft(s[:1], " \t\r\n") == "" {
		out = " " + out
	}
	if strings.TrimRight(s[len(s)-1:], " \t\r\n") == "" {
		out += " "
	}
	return out
}

// tidy trims each line and keeps at most one empty line between blocks.
func tidy(s string) string {
	var out []string
	empty := 0
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "•" {
			empty++
			continue
		}
		if empty > 0 && len(out) > 0 {
			out = append(out, "")
		}
		empty = 0
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
