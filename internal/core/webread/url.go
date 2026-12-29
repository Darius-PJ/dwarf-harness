package webread

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// Address is a parsed page address. Only Full includes the path and query.
type Address struct {
	site ledger.WebSite
	u    *url.URL
}

func (a Address) Site() ledger.WebSite { return a.site }
func (a Address) String() string       { return SiteText(a.site) }
func (a Address) GoString() string     { return a.String() }

func (a Address) Full() string {
	if a.u == nil {
		return ""
	}
	return a.u.String()
}

func defaultPort(scheme string) int64 {
	if scheme == "https" {
		return 443
	}
	return 80
}

func authority(site ledger.WebSite) string {
	if site.Port != defaultPort(site.Scheme) {
		return net.JoinHostPort(site.Host, strconv.FormatInt(site.Port, 10))
	}
	if strings.Contains(site.Host, ":") {
		return "[" + site.Host + "]"
	}
	return site.Host
}

// SiteText formats a canonical origin for the owner, without a default port.
func SiteText(site ledger.WebSite) string {
	return site.Scheme + "://" + authority(site)
}

// ParseSite accepts just an origin with an optional slash. For a valid page
// address instead, it returns the suggested site but still reports false.
func ParseSite(raw string) (ledger.WebSite, bool) {
	a, ok := Parse(raw)
	return a.site, ok && a.u.EscapedPath() == "/" && !strings.ContainsAny(raw, "?#")
}

// Parse accepts an absolute page address and drops its fragment.
func Parse(raw string) (Address, bool) { return parse(raw, nil) }

// Redirects and page links can have a base. Check the supplied spelling before
// resolution, so a reference can't discard a malformed authority or userinfo.
func parse(raw string, base *url.URL) (Address, bool) {
	if raw == "" || len(raw) > MaxAddressBytes || !utf8.ValidString(raw) || strings.ContainsFunc(raw, func(c rune) bool {
		return c == '\\' || unicode.IsSpace(c) || unicode.IsControl(c)
	}) {
		return Address{}, false
	}
	text, _, _ := strings.Cut(raw, "#")
	u, err := url.Parse(text)
	if err != nil || u.User != nil || u.Opaque != "" || u.Host == "" && (u.IsAbs() || strings.HasPrefix(text, "//")) {
		return Address{}, false
	}
	if !u.IsAbs() && base != nil {
		u = base.ResolveReference(u)
	}
	if u.Host == "" || strings.HasSuffix(u.Host, ":") || strings.ContainsFunc(u.Host, func(c rune) bool {
		return c >= utf8.RuneSelf || c == '%'
	}) {
		return Address{}, false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	ip, err := netip.ParseAddr(host)
	if strings.HasPrefix(u.Host, "[") != ip.Is6() {
		return Address{}, false
	}
	if err == nil {
		host = ip.Unmap().String()
	} else {
		// Valid already excludes decimal final labels. Also exclude hex
		// components that a system resolver may interpret as IPv4.
		last := host[strings.LastIndexByte(host, '.')+1:]
		if digits, ok := strings.CutPrefix(last, "0x"); ok && digits != "" && strings.Trim(digits, "0123456789abcdef") == "" {
			return Address{}, false
		}
	}
	site := ledger.WebSite{Scheme: u.Scheme, Host: host, Port: defaultPort(u.Scheme)}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return Address{}, false
		}
		site.Port = int64(n)
	}
	if !site.Valid() {
		return Address{}, false
	}
	u.Host = authority(site)
	if u.Path == "" {
		u.Path = "/"
	}
	if len(u.String()) > MaxAddressBytes {
		return Address{}, false
	}
	return Address{site: site, u: u}, true
}
