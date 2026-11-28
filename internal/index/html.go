package index

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// HTMLToText extracts readable text from an HTML body (for the index and as
// a fallback body).
func HTMLToText(src string) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	skip := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return collapse(b.String())
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			switch atom.Lookup(name) {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Noscript:
				skip++
			case atom.Br, atom.P, atom.Div, atom.Tr, atom.Li, atom.H1, atom.H2, atom.H3, atom.H4, atom.Table, atom.Blockquote:
				b.WriteByte('\n')
			case atom.Td, atom.Th:
				b.WriteByte(' ')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch atom.Lookup(name) {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Noscript:
				if skip > 0 {
					skip--
				}
			case atom.P, atom.Div, atom.Tr, atom.Li, atom.Table:
				b.WriteByte('\n')
			}
		case html.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		}
		if b.Len() > maxTextLen {
			return collapse(b.String())
		}
	}
}

// collapse normalises whitespace but keeps line breaks (max. one blank line).
func collapse(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, l := range lines {
		l = strings.Join(strings.Fields(l), " ")
		if l == "" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// dropElements are removed together with their content.
var dropElements = map[atom.Atom]bool{
	atom.Script: true, atom.Iframe: true, atom.Frame: true, atom.Frameset: true,
	atom.Object: true, atom.Embed: true, atom.Applet: true, atom.Base: true,
	atom.Link: true, atom.Meta: true, atom.Input: true, atom.Button: true,
	atom.Select: true, atom.Textarea: true, atom.Title: true, atom.Template: true,
	atom.Audio: true, atom.Video: true, atom.Source: true, atom.Track: true,
}

// unwrapElements are removed but their content is kept.
var unwrapElements = map[atom.Atom]bool{atom.Form: true, atom.Noscript: true}

// PrepareHTML makes an HTML body safe to show. It is rendered in a sandboxed
// iframe without scripts and with a restrictive CSP anyway; this is the
// second layer:
//   - scripts, frames, plugins, forms, <base>, <link>, <meta> (refresh!) are
//     removed, event handlers and javascript:/vbscript: URLs stripped;
//   - cid: references point to the message's own parts (partURL);
//   - remote images are disabled unless allowRemote (blocked is the number
//     of remote resources that were held back);
//   - links open in a new window without referrer.
func PrepareHTML(src string, partURL func(cid string) string, allowRemote bool) (out string, blocked int) {
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return "<pre>" + html.EscapeString(HTMLToText(src)) + "</pre>", 0
	}
	var clean func(n *html.Node)
	clean = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == html.CommentNode {
				n.RemoveChild(c)
				c = next
				continue
			}
			if c.Type == html.ElementNode {
				if dropElements[c.DataAtom] {
					n.RemoveChild(c)
					c = next
					continue
				}
				if unwrapElements[c.DataAtom] {
					// Move the children up, then continue with the first of
					// them so they are cleaned as well.
					if c.FirstChild != nil {
						next = c.FirstChild
					}
					for gc := c.FirstChild; gc != nil; {
						gnext := gc.NextSibling
						c.RemoveChild(gc)
						n.InsertBefore(gc, c)
						gc = gnext
					}
					n.RemoveChild(c)
					c = next
					continue
				}
				blocked += cleanAttrs(c, partURL, allowRemote)
			}
			clean(c)
			c = next
		}
	}
	clean(doc)
	var buf bytes.Buffer
	if err := html.Render(&buf, doc); err != nil {
		return "<pre>" + html.EscapeString(HTMLToText(src)) + "</pre>", 0
	}
	return buf.String(), blocked
}

func cleanAttrs(n *html.Node, partURL func(string) string, allowRemote bool) (blocked int) {
	kept := n.Attr[:0]
	isLink := n.DataAtom == atom.A || n.DataAtom == atom.Area
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		val := strings.TrimSpace(a.Val)
		lval := strings.ToLower(strings.Join(strings.Fields(val), ""))
		switch {
		case strings.HasPrefix(key, "on"), key == "srcdoc", key == "formaction", key == "action",
			key == "target", key == "ping", key == "http-equiv":
			continue
		case strings.HasPrefix(lval, "javascript:") || strings.HasPrefix(lval, "vbscript:") ||
			(strings.HasPrefix(lval, "data:") && !strings.HasPrefix(lval, "data:image/")):
			continue
		case key == "src" || key == "background" || key == "poster" || key == "srcset":
			switch {
			case strings.HasPrefix(lval, "cid:"):
				a.Val = partURL(strings.Trim(val[4:], "<>"))
			case strings.HasPrefix(lval, "data:image/"):
			case allowRemote:
			default:
				blocked++
				a.Key = "data-blocked-" + key
			}
		}
		kept = append(kept, a)
	}
	n.Attr = kept
	if isLink {
		n.Attr = append(n.Attr,
			html.Attribute{Key: "target", Val: "_blank"},
			html.Attribute{Key: "rel", Val: "noopener noreferrer"})
	}
	return blocked
}
