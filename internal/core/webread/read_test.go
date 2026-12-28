package webread

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func pageAddress(t *testing.T, raw string) Address {
	t.Helper()
	a, ok := Parse(raw)
	if !ok {
		t.Fatal("page address refused:", raw)
	}
	return a
}

func TestReadListedPageAndRedirect(t *testing.T) {
	t.Parallel()
	const body = "<p>untrusted page</p>"
	const target = "/item%2Fone?q=a+b"
	var connections, requests atomic.Int32
	destination := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		want := http.Header{
			"Accept":          {"text/html, text/*;q=0.9, application/json;q=0.9, */*;q=0.1"},
			"Accept-Encoding": {"identity"},
			"Connection":      {"close"},
			"User-Agent":      {"dwarf-harness/1"},
		}
		if req.Method != "GET" || req.Proto != "HTTP/1.1" || req.RequestURI != target || req.ContentLength != 0 ||
			req.Host != req.Context().Value(http.LocalAddrContextKey).(net.Addr).String() || !reflect.DeepEqual(req.Header, want) {
			t.Errorf("unexpected request: %s %s %s host=%q headers=%v body length=%d", req.Method, req.RequestURI, req.Proto, req.Host, req.Header, req.ContentLength)
		}
		w.Header().Set("Content-Type", "Text/HTML; charset=UTF-8")
		io.WriteString(w, body)
	}))
	destination.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	destination.Start()
	t.Cleanup(destination.Close)
	final, ok := ParseSite(destination.URL + "/")
	if !ok {
		t.Fatal("owner's site refused")
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Set-Cookie", "from=source")
		if req.URL.Path == "/start" {
			w.Header().Set("Location", "next")
		} else {
			w.Header().Set("Location", destination.URL+target+"#section")
		}
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(source.Close)
	asked := pageAddress(t, source.URL+"/start")
	listed := func(site ledger.WebSite, local bool) Decision {
		if local && (site == asked.Site() || site == final) {
			return Allowed
		}
		return Unlisted
	}
	page, failure := Read(t.Context(), asked, func(site ledger.WebSite, local bool) Decision {
		if site == final {
			return Unlisted
		}
		return listed(site, local)
	})
	if failure == nil || failure.Cause != RedirectUnlisted || failure.Site != final || page.Body != nil || connections.Load() != 0 {
		t.Fatalf("unlisted redirect: failure=%+v connections=%d", failure, connections.Load())
	}
	page, failure = Read(t.Context(), asked, listed)
	if failure != nil || string(page.Body) != body || page.URL.Full() != destination.URL+target ||
		page.MediaType != "text/html" || page.SHA256 != sha256.Sum256([]byte(body)) || page.Size != int64(len(body)) ||
		!slices.Equal(page.Sites, []ledger.WebSite{asked.Site(), final}) || connections.Load() != 1 || requests.Load() != 1 {
		t.Fatalf("listed read: failure=%+v url=%s sites=%v connections=%d requests=%d", failure, page.URL.Full(), page.Sites, connections.Load(), requests.Load())
	}
	wrapped := struct{ Page Address }{page.URL}
	if strings.Contains(fmt.Sprintf("%+v %#v", wrapped, wrapped), "item") {
		t.Error("ordinary address formatting disclosed the page path")
	}
	// A take during connection setup must stop the GET, not just disclosure.
	checks := 0
	_, failure = Read(t.Context(), page.URL, func(ledger.WebSite, bool) Decision {
		checks++
		if checks == 1 {
			return Allowed
		}
		return Refused
	})
	if failure == nil || *failure != (Failure{}) || requests.Load() != 1 {
		t.Fatalf("late refusal: failure=%+v requests=%d", failure, requests.Load())
	}
}

func TestPublicAddress(t *testing.T) {
	t.Parallel()
	for _, row := range []struct{ raw, origin string }{
		{"http://127.0.0.1:80/", "http://127.0.0.1"},
		{"https://[::ffff:192.168.1.1]:65535", "https://192.168.1.1:65535"},
		{"https://[2001:0DB8::1]:443", "https://[2001:db8::1]"},
	} {
		site, ok := ParseSite(row.raw)
		if !ok || SiteText(site) != row.origin {
			t.Errorf("%s did not select %s", row.raw, row.origin)
		}
	}
	for _, host := range []string{
		"127.1", "127.0x1", "1.2.3.0X4.", "example.0xabc", "example.org:", "example.org:0", "example.org:65536",
		"[fe80::1%25lan]", "[::ffff:0.0.0.0]", "224.0.0.1", "255.255.255.255",
	} {
		if _, ok := Parse("http://" + host); ok {
			t.Errorf("accepted invalid or ambiguous address %s", host)
		}
	}
	attached := []netip.Prefix{netip.MustParsePrefix("8.8.8.8/32"), netip.MustParsePrefix("2607:f8b0::1/64")}
	for _, text := range []string{
		"0.1.2.3", "10.1.0.1", "100.100.0.1", "127.0.0.1", "169.254.169.254", "172.31.0.1",
		"192.0.0.9", "192.0.2.1", "192.88.99.1", "::ffff:192.168.1.1", "198.19.1.1", "198.51.100.1",
		"203.0.113.1", "224.0.0.1", "240.1.2.3", "::1", "64:ff9b::808:808", "fc00::1", "fe80::1",
		"2001::1", "2001:db8::1", "2002::1", "3fff::1", "8.8.8.8", "2607:f8b0::2",
	} {
		if public(netip.MustParseAddr(text), attached) {
			t.Errorf("%s classified as public", text)
		}
	}
	for _, text := range []string{"1.1.1.1", "::ffff:8.8.4.4", "2606:4700:4700::1111"} {
		ip := netip.MustParseAddr(text)
		if !public(ip, attached) || public(ip, nil) {
			t.Errorf("%s needs a usable interface snapshot and no matching prefix", text)
		}
	}
}

func TestReadConnectsToCheckedAddress(t *testing.T) {
	t.Parallel()
	// The dial returns a real loopback connection instead of the requested
	// public peer. Even a successful TCP connection must not get the request.
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("GET sent to a peer other than the checked address")
	}))
	t.Cleanup(server.Close)
	port := server.Listener.Addr().(*net.TCPAddr).Port
	asked := pageAddress(t, fmt.Sprintf("http://Example.ORG.:%d/", port))
	answers := []netip.Addr{
		netip.MustParseAddr("2606:4700:4700::1111"), netip.MustParseAddr("93.184.216.35"), netip.MustParseAddr("93.184.216.34"),
	}
	var lookups, dials int
	r := reader{
		lookup: func(_ context.Context, network, host string) ([]netip.Addr, error) {
			lookups++
			if network != "ip" || host != "example.org." {
				t.Fatalf("lookup %s %s", network, host)
			}
			return answers, nil
		},
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials++
			if address != fmt.Sprintf("93.184.216.34:%d", port) {
				t.Fatalf("dialled %s instead of the selected peer", address)
			}
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}
	allow := func(ledger.WebSite, bool) Decision { return Allowed }
	_, failure := r.read(t.Context(), asked, allow)
	if failure == nil || failure.Cause != Unreachable || lookups != 1 || dials != 1 {
		t.Fatalf("wrong peer: failure=%+v lookups=%d dials=%d", failure, lookups, dials)
	}
	answers = append(answers, netip.MustParseAddr("10.0.0.1"))
	_, failure = r.read(t.Context(), asked, allow)
	if failure == nil || failure.Cause != AddressLocal || lookups != 2 || dials != 1 {
		t.Fatalf("mixed answers: failure=%+v lookups=%d dials=%d", failure, lookups, dials)
	}
}

func TestReadBounds(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	var held atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		switch req.URL.Path {
		case "/large":
			w.(http.Flusher).Flush() // no declared length
			io.WriteString(w, strings.Repeat("x", (2<<20)+1))
		case "/binary":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, "not a page")
		case "/held":
			held.Add(1)
			io.WriteString(w, "incomplete")
			w.(http.Flusher).Flush()
			cancel()
			<-release
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	for _, row := range []struct{ path, cause string }{{"/large", TooLarge}, {"/binary", NotText}, {"/held", Unreachable}} {
		asked := pageAddress(t, server.URL+row.path)
		page, failure := Read(ctx, asked, func(ledger.WebSite, bool) Decision { return Allowed })
		if failure == nil || failure.Cause != row.cause || failure.Site != asked.Site() || page.Body != nil {
			t.Fatalf("%s: failure=%+v body length=%d", row.path, failure, len(page.Body))
		}
	}
	if held.Load() != 1 {
		t.Fatalf("held page received %d requests", held.Load())
	}
}
