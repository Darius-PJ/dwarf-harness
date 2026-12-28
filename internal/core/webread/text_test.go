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
	for _, row := range []struct{ media, body, cause string }{
		{"text/html", "<script>hidden</script>", NotText},
		{"text/plain", "truncated \xe2", NotText},
		{"text/plain", strings.Repeat("x", MaxBodyBytes+1), TooLarge},
	} {
		text, err := Text(row.media, []byte(row.body), nil)
		if f, ok := err.(*Failure); !ok || f.Cause != row.cause || text != "" {
			t.Errorf("%s: expected whole refusal %s, got %d bytes, %v", row.media, row.cause, len(text), err)
		}
	}
}
