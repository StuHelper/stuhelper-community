package posts

import (
	"errors"
	stdhtml "html"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	boyaImageHost     = "bykc.buaa.edu.cn"
	boyaTextLimit     = 16000
	boyaHTMLLimit     = 32000
	boyaHomeworkLimit = 4000
)

// BoyaDescription holds the display forms derived from the same source.
type BoyaDescription struct {
	Text, HTML string
	Images     []string
}

// NormalizeBoyaDescription is also used by catalog migrations.
func NormalizeBoyaDescription(raw string) (BoyaDescription, error) {
	doc, err := cleanBoyaDocument(raw)
	if err != nil {
		return BoyaDescription{}, err
	}
	view := BoyaDescription{Text: boundedPlainText(doc.text.String(), boyaTextLimit), Images: doc.images}
	if doc.rich {
		output := boundedHTML{remaining: boyaHTMLLimit}
		output.children(&doc.root)
		view.HTML = output.body.String()
	}
	return view, nil
}

func normalizeBoyaHomework(raw string) (string, error) {
	doc, err := cleanBoyaDocument(raw)
	if err != nil {
		return "", err
	}
	return boundedPlainText(doc.text.String(), boyaHomeworkLimit), nil
}

type boyaDocument struct {
	root   html.Node
	text   strings.Builder
	rich   bool
	images []string
}

func cleanBoyaDocument(raw string) (*boyaDocument, error) {
	if !utf8.ValidString(raw) {
		return nil, errors.New("invalid UTF-8 in Boya text")
	}
	container := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(raw), container)
	if err != nil {
		return nil, err
	}
	var doc boyaDocument
	for _, node := range nodes {
		if node.Type == html.ElementNode {
			doc.rich = true
			break
		}
	}
	for _, node := range nodes {
		doc.clean(&doc.root, node)
	}
	return &doc, nil
}

func (d *boyaDocument) clean(parent, source *html.Node) {
	switch source.Type {
	case html.TextNode:
		text := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				if !d.rich && (r == '\n' || r == '\r') {
					return '\n'
				}
				return ' '
			}
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, source.Data)
		d.text.WriteString(text)
		parent.AppendChild(&html.Node{Type: html.TextNode, Data: text})
	case html.ElementNode:
		d.cleanElement(parent, source)
	}
}

func isBlockElement(name string) bool {
	switch name {
	case "p", "ul", "ol", "li", "blockquote", "h3", "h4", "table", "thead", "tbody", "tr":
		return true
	}
	return false
}

func isInlineOrParagraphParent(parent *html.Node) bool {
	if parent == nil {
		return false
	}
	switch parent.Data {
	case "p", "a", "strong", "b", "em", "i", "u", "h3", "h4":
		return true
	}
	return false
}

func (d *boyaDocument) cleanElement(parent, source *html.Node) {
	name := source.Data
	switch name {
	case "script", "style", "iframe", "object", "embed", "form", "input", "svg", "meta", "link":
		return
	}
	if source.Namespace != "" {
		return
	}
	var attrs []html.Attribute
	var keep, paragraph bool
	switch name {
	case "p", "ul", "ol", "li", "blockquote", "h3", "h4", "table", "thead", "tbody", "tr", "br":
		keep, paragraph = true, true
	case "div", "section":
		paragraph = true
	case "strong", "b", "em", "i", "u", "th", "td":
		keep = true
	case "a":
		if href := boyaURL(attribute(source, "href"), false); href != "" {
			keep = true
			attrs = []html.Attribute{{Key: "href", Val: href}}
		}
	case "img":
		src := boyaURL(attribute(source, "src"), true)
		if src == "" {
			return
		}
		keep = true
		attrs = []html.Attribute{{Key: "src", Val: src}}
		if alt := attribute(source, "alt"); strings.TrimSpace(alt) != "" && !strings.ContainsFunc(alt, unicode.IsControl) {
			attrs = append(attrs, html.Attribute{Key: "alt", Val: alt})
		}
		if len(d.images) < 20 && !slices.Contains(d.images, src) {
			d.images = append(d.images, src)
		}
	}
	if keep && isBlockElement(name) && isInlineOrParagraphParent(parent) {
		// Prevent invalid block nesting inside <p> or inline tags (e.g. <p><h3>...</h3></p>).
		keep = false
		paragraph = true
	}
	if paragraph {
		d.text.WriteByte('\n')
	}
	if keep {
		element := &html.Node{Type: html.ElementNode, Data: name, Attr: attrs}
		parent.AppendChild(element)
		parent = element
	}
	for child := source.FirstChild; child != nil; child = child.NextSibling {
		d.clean(parent, child)
	}
	if paragraph {
		d.text.WriteByte('\n')
	} else if name == "td" || name == "th" {
		d.text.WriteByte(' ')
	}
}

func attribute(node *html.Node, key string) string {
	for _, a := range node.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val
		}
	}
	return ""
}

func boyaURL(raw string, image bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, '\\') || strings.ContainsFunc(raw, unicode.IsControl) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" {
		return ""
	}
	if image && u.Scheme == "" && u.Host == "" && strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		u.Scheme, u.Host = "https", boyaImageHost
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	if image {
		if strings.EqualFold(path.Base(u.Path), "spacer.gif") || strings.EqualFold(path.Base(u.Query().Get("file")), "spacer.gif") {
			return ""
		}
		host := strings.ToLower(u.Hostname())
		if u.Scheme == "http" {
			if host == boyaImageHost || strings.HasSuffix(host, ".buaa.edu.cn") {
				u.Scheme = "https"
				if u.Port() == "80" {
					u.Host = host
				}
			} else {
				return ""
			}
		}
	}
	final := u.String()
	if utf8.RuneCountInString(final) > 2048 {
		return ""
	}
	return final
}

func boundedPlainText(raw string, limit int) string {
	lines := []string{}
	for _, line := range strings.Split(raw, "\n") {
		if line := strings.Join(strings.Fields(line), " "); line != "" {
			lines = append(lines, line)
		}
	}
	normalized := strings.Join(lines, "\n")
	for offset := range normalized {
		if limit == 0 {
			return strings.TrimSpace(normalized[:offset])
		}
		limit--
	}
	return normalized
}

type boundedHTML struct {
	body      strings.Builder
	remaining int
}

func (b *boundedHTML) write(value string) bool {
	size := utf8.RuneCountInString(value)
	if size > b.remaining {
		return false
	}
	b.remaining -= size
	b.body.WriteString(value)
	return true
}

func (b *boundedHTML) children(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if !b.render(child) {
			return false
		}
	}
	return true
}

func (b *boundedHTML) render(node *html.Node) bool {
	if node.Type == html.TextNode {
		if b.write(stdhtml.EscapeString(node.Data)) {
			return true
		}
		for _, r := range node.Data {
			if !b.write(stdhtml.EscapeString(string(r))) {
				return false
			}
		}
		return true
	}
	start := html.Token{Type: html.StartTagToken, Data: node.Data, Attr: node.Attr}.String()
	if node.Data == "img" || node.Data == "br" {
		return b.write(start)
	}
	end := "</" + node.Data + ">"
	b.remaining -= len(end)
	if !b.write(start) {
		b.remaining += len(end)
		return false
	}
	complete := b.children(node)
	b.remaining += len(end)
	b.write(end)
	return complete
}
