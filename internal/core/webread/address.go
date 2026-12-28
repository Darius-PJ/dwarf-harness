package webread

import (
	"context"
	"net"
	"net/netip"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

var globalIPv6 = netip.MustParsePrefix("2000::/3")

var excluded = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

// Each interface prefix includes its own address, even on a host route.
// A missing or unreadable snapshot cannot establish public reachability.
func interfaces() []netip.Prefix {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	prefixes := make([]netip.Prefix, 0, len(addrs))
	for _, addr := range addrs {
		// Windows also reports anycast addresses without a network mask.
		if host, ok := addr.(*net.IPAddr); ok {
			ip, ok := netip.AddrFromSlice(host.IP)
			if !ok {
				return nil
			}
			ip = ip.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(addr.String())
		if err != nil {
			return nil
		}
		prefixes = append(prefixes, p)
	}
	return prefixes
}

func public(ip netip.Addr, attached []netip.Prefix) bool {
	ip = ip.Unmap()
	if len(attached) == 0 || !ip.IsValid() || ip.Zone() != "" || ip.Is6() && !globalIPv6.Contains(ip) {
		return false
	}
	for _, block := range excluded {
		if block.Contains(ip) {
			return false
		}
	}
	for _, block := range attached {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

// Local reports whether a valid site needs an exact listing. It may enumerate
// interfaces, so call it outside Core locks. Names are checked at resolution.
func Local(site ledger.WebSite) bool {
	if site.Host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(site.Host)
	return err == nil && !public(ip, interfaces())
}

func (r reader) resolve(ctx context.Context, site ledger.WebSite) (netip.Addr, *Failure) {
	if site.Host == "localhost" {
		return netip.MustParseAddr("127.0.0.1"), nil
	}
	if ip, err := netip.ParseAddr(site.Host); err == nil {
		return ip, nil
	}
	lookup := r.lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	ctx, cancel := context.WithTimeout(ctx, phaseTimeout)
	defer cancel()
	answers, err := lookup(ctx, "ip", site.Host+".")
	if err != nil || len(answers) == 0 || ctx.Err() != nil {
		return netip.Addr{}, &Failure{Cause: Unreachable, Site: site}
	}
	attached := interfaces()
	var chosen netip.Addr
	for _, ip := range answers {
		ip = ip.Unmap()
		if !public(ip, attached) {
			return netip.Addr{}, &Failure{Cause: AddressLocal, Site: site}
		}
		// Addr.Less orders all IPv4 before IPv6, then by numeric value.
		if !chosen.IsValid() || ip.Less(chosen) {
			chosen = ip
		}
	}
	return chosen, nil
}
