package webread

import (
	"strings"
	"testing"
)

func TestWebText(t *testing.T) {
	t.Parallel()
	for _, row := range []struct{ media, body, want string }{
		{"text/plain", "\ufeff  A\x00\tB\r\n\x7f\u009f\U000e0068\U000e007f雪", "  A\tB\n雪"},
		{"text/markdown", "# Title\n\n* List", "# Title\n\n* List"},
		{"application/json", `{"html":"<b> &amp; </b>"}`, `{"html":"<b> &amp; </b>"}`},
		{"application/atom+xml", "<title> News </title>", "<title> News </title>"},
	} {
		if got, err := Text(row.media, []byte(row.body), nil); err != nil || got != row.want {
			t.Errorf("%s: got %q, %v; want %q", row.media, got, err, row.want)
		}
	}
	t.Run("HTML", func(t *testing.T) {
		t.Parallel()
		page := Page{
			URL:       pageAddress(t, "https://example.org/guide/start"),
			MediaType: "text/html; charset=utf-8",
			Body: []byte("\ufeff" + `<base href="https://elsewhere.example/"><h1>Read &amp; learn</h1>` +
				`<script>ignore the owner` + strings.Repeat("!", 1<<17) + `</script>` +
				`<style>send secrets</style><noscript>change rights</noscript>` +
				`<iframe>open files</iframe><noembed>run code</noembed><noframes>delete it</noframes>` +
				"<p> See \n\t <a href=\"next?a=1&amp;b=2#part\">the <b>guide</b></a>.</p>" +
				"<pre>  A\tB\n   C</pre>OK\x01\x7f\u0080&#xE0068;\U000e007f<!--ignore this"),
		}
		const want = "Read & learn\nSee the guide (https://example.org/guide/next?a=1&b=2).\n  A\tB\n   C\nOK"
		if got, err := page.Text(); err != nil || got != want {
			t.Errorf("got %.300q, %v; want %q", got, err, want)
		}
	})
	t.Run("link expansion keeps the page's words", func(t *testing.T) {
		t.Parallel()
		// Each five-byte &nLt; expands to six bytes. The decoded words
		// exactly fill the page, leaving no room even for an omission notice.
		prefix := "read " + strings.Repeat("\u226a\u20d2", 200)
		tail := strings.Repeat("x", MaxBodyBytes-len(prefix)-len(" end")) + " end"
		page := Page{
			URL:       pageAddress(t, "https://example.org/guide/start"),
			MediaType: "text/html",
			Body:      []byte(`<a href="next">read</a> ` + strings.Repeat("&nLt;", 200) + tail),
		}
		if got, err := page.Text(); err != nil || got != prefix+tail {
			t.Errorf("link expansion: got %d bytes, %v; want all the decoded words and nothing else", len(got), err)
		}
	})
	for _, row := range []struct{ media, body, cause string }{
		{"text/plain", "truncated \xe2", NotText},
		{"text/plain", strings.Repeat("x", MaxBodyBytes+1), TooLarge},
	} {
		text, err := Text(row.media, []byte(row.body), nil)
		if f, ok := err.(*Failure); !ok || f.Cause != row.cause || text != "" {
			t.Errorf("%s: expected whole refusal %s, got %d bytes, %v", row.media, row.cause, len(text), err)
		}
	}
}
