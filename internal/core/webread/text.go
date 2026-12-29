package webread

import (
	"bytes"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Text uses the final page address without exposing its mutable URL.
func (p Page) Text() (string, error) {
	return Text(p.MediaType, p.Body, p.URL.u)
}

// Text extracts untrusted text from HTML and preserves other text as served,
// except for a leading BOM, controls and invisible Unicode tags. Never sniff
// a missing type.
func Text(mediaType string, body []byte, base *url.URL) (string, error) {
	if len(body) > MaxBodyBytes {
		return "", &Failure{Cause: TooLarge}
	}
	kind, ok := textType(http.Header{"Content-Type": {mediaType}})
	if !ok || !utf8.Valid(body) {
		return "", &Failure{Cause: NotText}
	}
	body = bytes.TrimPrefix(body, []byte("\ufeff"))
	if kind == "text/html" {
		return extractHTML(body, base), nil
	}
	return strings.Map(pageRune, string(body)), nil
}

func pageRune(r rune) rune {
	if r < ' ' && r != '\t' && r != '\n' || r >= 0x7f && r <= 0x9f || r >= 0xe0000 && r <= 0xe007f {
		return -1
	}
	return r
}

func extractHTML(body []byte, base *url.URL) string {
	// The body already bounds the tokenizer. A single text or script token
	// can span almost all of it. Raw partitions the input before unescaping.
	z := html.NewTokenizer(bytes.NewReader(body))
	remaining := len(body)
	var out htmlText
	var drop bool
	var target string
	var linkStart int
	for {
		token := z.Next()
		remaining -= len(z.Raw())
		switch token {
		case html.ErrorToken: // EOF: the reader is in memory and has no token limit.
			return out.result()
		case html.TextToken:
			if !drop {
				out.write(string(z.Text()))
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, attrs := z.TagName()
			switch string(name) {
			case "script", "style", "noscript", "iframe", "noembed", "noframes":
				// The tokenizer treats the content up to the matching end tag
				// as raw text, even when it looks like more tags.
				drop = token != html.EndTagToken
			case "pre":
				out.pre = token != html.EndTagToken
				out.sep = '\n'
			case "address", "article", "aside", "blockquote", "br", "caption", "dd", "details",
				"dialog", "div", "dl", "dt", "fieldset", "figcaption", "figure", "footer",
				"form", "h1", "h2", "h3", "h4", "h5", "h6", "header", "hgroup", "hr",
				"li", "main", "menu", "nav", "ol", "p", "section", "summary", "table",
				"tbody", "td", "tfoot", "th", "thead", "title", "tr", "ul":
				out.sep = '\n'
			case "a":
				if token == html.StartTagToken {
					linkStart = out.text.Len()
					target = linkTarget(z, attrs, base)
				} else if token == html.EndTagToken && target != "" {
					out.endLink(target, linkStart, remaining)
					target = ""
				}
			}
		}
	}
}

func linkTarget(z *html.Tokenizer, attrs bool, base *url.URL) string {
	for attrs {
		key, value, more := z.TagAttr()
		attrs = more
		if string(key) != "href" {
			continue
		}
		a, ok := parse(strings.TrimSpace(string(value)), base)
		if !ok {
			return ""
		}
		target := a.Full()
		if base != nil && target == base.String() {
			return ""
		}
		return target
	}
	return ""
}

type htmlText struct {
	text    strings.Builder
	sep     byte // pending whitespace: a block break takes precedence over a space
	pre     bool
	omitted bool
}

func (out *htmlText) write(s string) {
	for _, r := range s {
		if pageRune(r) < 0 {
			continue
		}
		if !out.pre && unicode.IsSpace(r) {
			if out.sep == 0 {
				out.sep = ' '
			}
			continue
		}
		if out.sep != 0 {
			if out.text.Len() > 0 && !strings.HasSuffix(out.text.String(), "\n") {
				out.text.WriteByte(out.sep)
			}
			out.sep = 0
		}
		out.text.WriteRune(r)
	}
}

const omittedLinks = "\n[Some link addresses were left out because this page has too many.]"

func (out *htmlText) endLink(target string, start, remaining int) {
	if strings.TrimSpace(out.text.String()[start:]) == target {
		return
	}
	// A short relative href can repeat a long base many times. Leave room
	// for all remaining page bytes, the separating space and parentheses,
	// and one notice in case this or a later address does not fit.
	if out.text.Len()+len(target)+3+remaining+len(omittedLinks) > MaxBodyBytes {
		out.omitted = true
		return
	}
	out.write(" (" + target + ")")
}

func (out *htmlText) result() string {
	text := out.text.String()
	var notice string
	if out.omitted {
		notice = omittedLinks
	}
	if limit := MaxBodyBytes - len(notice); len(text) > limit {
		for !utf8.RuneStart(text[limit]) {
			limit--
		}
		text = text[:limit]
	}
	return text + notice
}
