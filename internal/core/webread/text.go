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

func controlOrTag(r rune) bool {
	return unicode.IsControl(r) || r >= 0xe0000 && r <= 0xe007f
}

func pageRune(r rune) rune {
	if r != '\t' && r != '\n' && controlOrTag(r) {
		return -1
	}
	return r
}

func extractHTML(body []byte, base *url.URL) string {
	// The body already bounds the tokenizer. A single text or script token
	// can span almost all of it.
	z := html.NewTokenizer(bytes.NewReader(body))
	var out htmlText
	var drop bool
	var target string
	var linkStart int
	for {
		token := z.Next()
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
				if token == html.StartTagToken && out.linkBytes <= MaxBodyBytes {
					linkStart = out.text.Len()
					target = linkTarget(z, attrs, base)
				} else if token == html.EndTagToken && target != "" {
					out.endLink(target, linkStart)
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
		// Never turn a link into a different destination by filtering it.
		href := string(value)
		if strings.ContainsFunc(href, controlOrTag) {
			return ""
		}
		a, ok := parse(strings.TrimSpace(href), base)
		if !ok {
			return ""
		}
		target := a.Full()
		if strings.ContainsFunc(target, controlOrTag) || base != nil && target == base.String() {
			return ""
		}
		return target
	}
	return ""
}

type htmlText struct {
	text      strings.Builder
	sep       byte // pending whitespace: a block break takes precedence over a space
	pre       bool
	links     []linkNote
	linkBytes int // includes the first note that could not possibly fit
}

type linkNote struct {
	at   int // byte offset in the decoded words, before inserting any notes
	text string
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

func (out *htmlText) endLink(target string, start int) {
	words := out.text.String()
	if strings.TrimSpace(words[start:]) == target {
		return
	}
	sep := " "
	if len(words) == 0 && len(out.links) == 0 || strings.HasSuffix(words, "\n") {
		sep = ""
	} else if out.sep == '\n' {
		sep = "\n"
	}
	note := sep + "(" + target + ")"
	// A short relative href can repeat a long base many times. Stop
	// collecting once the notes alone would exceed the output bound.
	out.linkBytes += len(note)
	if out.linkBytes <= MaxBodyBytes {
		out.links = append(out.links, linkNote{at: len(words), text: note})
	}
}

func (out *htmlText) result() string {
	// References can expand when decoded. Only the finished words tell us
	// how many bytes are left for link addresses and an omission notice.
	words := out.text.String()
	if len(words) > MaxBodyBytes {
		end := MaxBodyBytes
		for !utf8.RuneStart(words[end]) {
			end--
		}
		return words[:end]
	}
	if len(out.links) == 0 {
		return words
	}
	room := MaxBodyBytes - len(words)
	var notice string
	if out.linkBytes > room && len(omittedLinks) <= room {
		notice = omittedLinks
		room -= len(notice)
	}
	var result strings.Builder
	result.Grow(min(MaxBodyBytes, len(words)+out.linkBytes))
	start := 0
	for _, link := range out.links {
		if len(link.text) > room {
			break
		}
		result.WriteString(words[start:link.at])
		result.WriteString(link.text)
		room -= len(link.text)
		start = link.at
	}
	result.WriteString(words[start:])
	result.WriteString(notice)
	return result.String()
}
