package webread

import (
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Text uses the final page address without exposing its mutable URL.
func (p Page) Text() (string, error) {
	return Text(p.MediaType, p.Body, p.URL.u)
}

// Text returns untrusted UTF-8 text, preserving whitespace but excluding
// control characters and invisible Unicode tags. Never sniff a missing type.
func Text(mediaType string, body []byte, base *url.URL) (string, error) {
	if len(body) > MaxBodyBytes {
		return "", &Failure{Cause: TooLarge}
	}
	kind, ok := textType(http.Header{"Content-Type": {mediaType}})
	if !ok || kind == "text/html" || !utf8.Valid(body) {
		return "", &Failure{Cause: NotText}
	}
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' && r != '\n' || r >= 0x7f && r <= 0x9f || r >= 0xe0000 && r <= 0xe007f {
			return -1
		}
		return r
	}, strings.TrimPrefix(string(body), "\ufeff")), nil
}
