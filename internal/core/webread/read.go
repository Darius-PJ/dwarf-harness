package webread

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// Provisional bounds. The caller separately limits the escaped tool result.
const (
	MaxAddressBytes = 2048
	MaxBodyBytes    = 2 << 20
	maxRedirects    = 5
	maxHeaderBytes  = 32 << 10
	readTimeout     = 20 * time.Second
	phaseTimeout    = 5 * time.Second // each lookup, connection and handshake
)

// Decision is the caller's current authority for one site. Only a region
// miss is Unlisted. Any other denial or error is Refused.
type Decision uint8

const (
	Refused Decision = iota
	Unlisted
	Allowed
)

const (
	SiteUnlisted     = "web_site_unlisted"
	RedirectUnlisted = "web_redirect_unlisted"
	AddressLocal     = "web_address_local"
	Unreachable      = "web_unreachable"
	TLSFailed        = "web_tls_failed"
	HTTPStatus       = "web_http_status"
	RedirectRefused  = "web_redirect_refused"
	NotText          = "web_not_text"
	TooLarge         = "web_too_large"
)

// Failure holds no server text. An empty Cause is the caller's fixed refusal,
// with neither a site nor a status. HTTPStatus is set only for web_http_status.
type Failure struct {
	Cause      string
	Site       ledger.WebSite
	HTTPStatus int
}

func (*Failure) Error() string { return "web read failed" }

// Page is the complete response body, before text extraction. Sites lists
// contacted origins once each, in first-contact order, for disclosure checks.
type Page struct {
	URL       Address
	MediaType string
	Size      int64
	SHA256    ledger.Digest
	Body      []byte
	Sites     []ledger.WebSite
}

type reader struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
	tls    func(string) *tls.Config
}

// Read calls allow(site, local) before resolution and again on the verified
// connection, for every hop. No result, including a failure, invites a retry.
func Read(ctx context.Context, asked Address, allow func(ledger.WebSite, bool) Decision) (Page, *Failure) {
	return reader{}.read(ctx, asked, allow)
}

func (r reader) read(ctx context.Context, a Address, allow func(ledger.WebSite, bool) Decision) (Page, *Failure) {
	if a.u == nil || allow == nil {
		return Page{}, &Failure{}
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	var sites []ledger.WebSite
	for hop := 0; ; hop++ {
		page, next, failure := r.hop(ctx, a, hop, allow)
		if failure != nil {
			return Page{}, failure
		}
		if !slices.Contains(sites, a.site) {
			sites = append(sites, a.site)
		}
		if next.u == nil {
			page.Sites = sites
			return page, nil
		}
		a = next
	}
}

func (r reader) hop(ctx context.Context, a Address, hop int, allow func(ledger.WebSite, bool) Decision) (Page, Address, *Failure) {
	check := func(bool) *Failure {
		if ctx.Err() != nil {
			return &Failure{Cause: Unreachable, Site: a.site}
		}
		switch allow(a.site, Local(a.site)) {
		case Allowed:
			return nil
		case Unlisted:
			if hop == 0 {
				return &Failure{Cause: SiteUnlisted, Site: a.site}
			}
			return &Failure{Cause: RedirectUnlisted, Site: a.site}
		default:
			return &Failure{}
		}
	}
	req := (&http.Request{
		Method: http.MethodGet, URL: a.u, Host: a.u.Host, Close: true,
		Header: http.Header{
			"User-Agent":      {"dwarf-harness/1"},
			"Accept":          {"text/html, text/*;q=0.9, application/json;q=0.9, */*;q=0.1"},
			"Accept-Encoding": {"identity"},
		},
	}).WithContext(ctx)
	conn, failure := r.connect(ctx, a.site, check)
	if failure != nil {
		return Page{}, Address{}, failure
	}
	defer conn.Close()
	resp, err := roundTrip(req, conn)
	if err != nil {
		return Page{}, Address{}, &Failure{Cause: Unreachable, Site: a.site}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		page, failure := receive(ctx, a, resp)
		return page, Address{}, failure
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		locations := resp.Header.Values("Location")
		if hop < maxRedirects && len(locations) == 1 {
			next, ok := parse(locations[0], a.u)
			if ok && !(a.site.Scheme == "https" && next.site.Scheme == "http") {
				return Page{}, next, nil
			}
		}
		return Page{}, Address{}, &Failure{Cause: RedirectRefused, Site: a.site}
	default:
		return Page{}, Address{}, &Failure{Cause: HTTPStatus, Site: a.site, HTTPStatus: resp.StatusCode}
	}
}

// Keep both authorization calls on the caller's goroutine. A transport-owned
// dial can outlive cancellation of the request that caused it.
func (r reader) connect(ctx context.Context, site ledger.WebSite, check func(verified bool) *Failure) (net.Conn, *Failure) {
	if failure := check(false); failure != nil {
		return nil, failure
	}
	var config *tls.Config
	if site.Scheme == "https" {
		configure := r.tls
		if configure == nil {
			configure = serverTLS
		}
		config = configure(site.Host)
		if config == nil {
			return nil, &Failure{Cause: TLSFailed, Site: site}
		}
	}
	ip, failure := r.resolve(ctx, site)
	if failure != nil {
		return nil, failure
	}
	dial := r.dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	want := netip.AddrPortFrom(ip, uint16(site.Port))
	connectCtx, cancel := context.WithTimeout(ctx, phaseTimeout)
	conn, err := dial(connectCtx, "tcp", want.String())
	cancel()
	if err != nil {
		return nil, &Failure{Cause: Unreachable, Site: site}
	}
	peer, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || peer.AddrPort().Addr().Unmap() != ip || peer.Port != int(site.Port) {
		conn.Close()
		return nil, &Failure{Cause: Unreachable, Site: site}
	}
	if config != nil {
		secure := tls.Client(conn, config)
		handshakeCtx, cancel := context.WithTimeout(ctx, phaseTimeout)
		err := secure.HandshakeContext(handshakeCtx)
		ended := handshakeCtx.Err() != nil
		cancel()
		if err != nil {
			conn.Close()
			if ended {
				return nil, &Failure{Cause: Unreachable, Site: site}
			}
			return nil, &Failure{Cause: TLSFailed, Site: site}
		}
		conn = secure
	}
	if failure := check(true); failure != nil {
		conn.Close()
		return nil, failure
	}
	return conn, nil
}

func roundTrip(req *http.Request, conn net.Conn) (*http.Response, error) {
	var taken atomic.Bool
	take := func(context.Context, string, string) (net.Conn, error) {
		if taken.Swap(true) {
			return nil, net.ErrClosed
		}
		return conn, nil
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	tr := &http.Transport{
		Proxy: nil, Protocols: protocols, DisableCompression: true, DisableKeepAlives: true,
		DialContext: take, DialTLSContext: take, MaxResponseHeaderBytes: maxHeaderBytes,
	}
	return tr.RoundTrip(req)
}

func receive(ctx context.Context, a Address, resp *http.Response) (Page, *Failure) {
	if resp.ContentLength > MaxBodyBytes {
		return Page{}, &Failure{Cause: TooLarge, Site: a.site}
	}
	mediaType, ok := textType(resp.Header)
	if !ok {
		return Page{}, &Failure{Cause: NotText, Site: a.site}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBodyBytes+1))
	if len(body) > MaxBodyBytes {
		return Page{}, &Failure{Cause: TooLarge, Site: a.site}
	}
	if err != nil || ctx.Err() != nil {
		return Page{}, &Failure{Cause: Unreachable, Site: a.site}
	}
	return Page{URL: a, MediaType: mediaType, Size: int64(len(body)), SHA256: sha256.Sum256(body), Body: body}, nil
}

func textType(h http.Header) (string, bool) {
	if enc := h.Values("Content-Encoding"); len(enc) > 1 || len(enc) == 1 && !strings.EqualFold(enc[0], "identity") {
		return "", false
	}
	if len(h.Values("Content-Type")) != 1 {
		return "", false
	}
	mediaType, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil {
		return "", false
	}
	if charset, ok := params["charset"]; ok {
		switch strings.ToLower(charset) {
		case "utf-8", "utf8", "us-ascii":
		default:
			return "", false
		}
	}
	kind, subtype, _ := strings.Cut(mediaType, "/")
	return mediaType, kind == "text" && subtype != "" || kind == "application" &&
		(subtype == "json" || subtype == "xml" || strings.HasSuffix(subtype, "+json") || strings.HasSuffix(subtype, "+xml"))
}
