package webread

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestExchangeExactEndpoint(t *testing.T) {
	t.Parallel()
	sink := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("redirect sink contacted")
	}))
	t.Cleanup(sink.Close)
	const path = "/service%2Fone"
	const payload = `{"jsonrpc":"2.0","id":"once","method":"tools/call","params":{"name":"apply","arguments":{}}}`
	var received atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != payload || req.Method != "POST" || req.RequestURI != path || req.Proto != "HTTP/1.1" ||
			!req.Close || req.Header.Get("Authorization") != "Bearer example-only" || req.Header.Get("Accept-Encoding") != "identity" {
			t.Error("wrong request at the listed endpoint")
		}
		if received.Add(1) == 1 {
			w.Header().Set("Location", sink.URL)
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		// The service has consumed the action; drop the response.
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	r := reader{
		tls: func(host string) *tls.Config {
			return &tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS12}
		},
		lookup: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	a := pageAddress(t, server.URL+path)
	req := Request{Method: "POST", Header: http.Header{"Authorization": {"Bearer example-only"}}, Body: []byte(payload)}
	allow := func(bool) bool { return true }
	var status int
	receive := func(code int, _ http.Header, _ io.Reader) { status = code }
	private := pageAddress(t, "https://service.example/online")
	if f := r.exchange(ctx, private, req, allow, receive); f == nil || f.Cause != AddressLocal {
		t.Fatal("DNS name resolving privately was not refused")
	}
	if f := r.exchange(ctx, a, req, func(verified bool) bool { return !verified }, receive); f == nil || f.Cause != "" || received.Load() != 0 {
		t.Fatal("late authority refusal failed to stop the POST")
	}
	if f := r.exchange(ctx, a, req, allow, receive); f != nil || status != http.StatusTemporaryRedirect || received.Load() != 1 {
		t.Fatalf("listed address: status=%d failure=%v requests=%d", status, f, received.Load())
	}
	status = 0
	if f := r.exchange(ctx, a, req, allow, receive); f == nil || f.Cause != Unreachable || status != 0 || received.Load() != 2 {
		t.Fatalf("lost response: status=%d failure=%v requests=%d", status, f, received.Load())
	}
}
