package outbound

import (
	"net/netip"
	"slices"
)

// rule decides which addresses a guard may connect to. Any value but
// floorRule is as strict as publicRule.
type rule string

const (
	floorRule  rule = "floor"  // everything but the floor
	publicRule rule = "public" // public addresses alone
)

// nat64 is the prefix that carries an IPv4 address in its last four bytes
// (RFC 6052 section 2.1).
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// usedIPv6 holds the IPv6 addresses outside the floor, before its own ranges
// are taken out. The rest is multicast, link-local, unassigned, or set aside
// for a special use, e.g. 5f00::/16 for segment routing (RFC 9602). Of it
// only NAT64's prefix and IPv4-mapped addresses can be reached: allows judges
// both by the IPv4 address inside.
var usedIPv6 = []netip.Prefix{
	netip.MustParsePrefix("2000::/3"), // the only space IANA assigns global unicast from (https://www.iana.org/assignments/ipv6-address-space)
	netip.MustParsePrefix("::1/128"),  // loopback, in operatorNetwork
	netip.MustParsePrefix("fc00::/7"), // unique local, in operatorNetwork
}

// floor holds the ranges every rule refuses, beside the IPv6 addresses
// usedIPv6 leaves out.
var floor = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // "this network" (RFC 791 section 3.2)
	netip.MustParsePrefix("169.254.0.0/16"), // link-local (RFC 3927), which holds the cloud metadata services, and Podman's address for a rootless container's host, 169.254.1.2 (https://docs.podman.io/en/latest/markdown/podman-run.1.html, "--network", "pasta")
	netip.MustParsePrefix("224.0.0.0/4"),    // multicast (RFC 5771)
	netip.MustParsePrefix("240.0.0.0/4"),    // reserved (RFC 1112 section 4), with 255.255.255.255
	netip.MustParsePrefix("2001::/32"),      // Teredo, which tunnels IPv4 (RFC 4380)
	netip.MustParsePrefix("2002::/16"),      // 6to4, which tunnels IPv4 (RFC 3056)

	// Cloud platforms' own services outside link-local space. Most answer any
	// program on the machine, some with its credentials.
	netip.MustParsePrefix("168.63.129.16/32"),       // Azure: https://learn.microsoft.com/en-us/azure/virtual-network/what-is-ip-address-168-63-129-16
	netip.MustParsePrefix("100.100.100.200/32"),     // Alibaba Cloud: https://www.alibabacloud.com/help/en/ecs/user-guide/view-instance-metadata
	netip.MustParsePrefix("fd00:ec2::254/128"),      // AWS: https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instancedata-data-retrieval.html
	netip.MustParsePrefix("fd00:ec2::23/128"),       // AWS EKS Pod Identity: https://docs.aws.amazon.com/eks/latest/userguide/pod-id-agent-setup.html
	netip.MustParsePrefix("fd20:ce::254/128"),       // Google Cloud: https://docs.cloud.google.com/compute/docs/metadata/overview
	netip.MustParsePrefix("fd00:c1::a9fe:a9fe/128"), // Oracle Cloud: https://docs.oracle.com/en-us/iaas/Content/Compute/Tasks/gettingmetadata.htm
	netip.MustParsePrefix("fd00:a9fe:a9fe::1/128"),  // Akamai Cloud: https://techdocs.akamai.com/cloud-computing/docs/metadata-service-api
	netip.MustParsePrefix("fd00:42::42/128"),        // Scaleway: https://github.com/scaleway/docs-content/blob/main/pages/instances/how-to/use-cloud-init.mdx
}

// operatorNetwork holds the ranges that are not public: the machine itself,
// the networks around it, and blocks no public server uses. It cannot hold a
// machine on that network with a public IPv6 address, which counts as public
// (#252 tracks ranges an operator refuses).
var operatorNetwork = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),      // private (RFC 1918)
	netip.MustParsePrefix("172.16.0.0/12"),   // private (RFC 1918)
	netip.MustParsePrefix("192.168.0.0/16"),  // private (RFC 1918)
	netip.MustParsePrefix("100.64.0.0/10"),   // shared address space, e.g. a provider's NAT (RFC 6598)
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback (RFC 1122 section 3.2.1.3)
	netip.MustParsePrefix("::1/128"),         // loopback (RFC 4291 section 2.5.3)
	netip.MustParsePrefix("fc00::/7"),        // unique local (RFC 4193)
	netip.MustParsePrefix("192.0.0.0/24"),    // protocol assignments (RFC 6890), whole: its few public anycast addresses serve no web feature
	netip.MustParsePrefix("2001::/23"),       // protocol assignments (RFC 2928), whole for the same reason
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation (RFC 5737)
	netip.MustParsePrefix("198.51.100.0/24"), // documentation (RFC 5737)
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation (RFC 5737)
	netip.MustParsePrefix("2001:db8::/32"),   // documentation (RFC 3849)
	netip.MustParsePrefix("3fff::/20"),       // documentation (RFC 9637)
	netip.MustParsePrefix("192.88.99.0/24"),  // former 6to4 relays (RFC 7526)
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking (RFC 2544)
}

// allows reports whether r lets a connection go to addr.
func (r rule) allows(addr netip.Addr) bool {
	// 1. Reduce addr to the address the tables name. A prefix never contains
	// an address with a zone (netip.Prefix.Contains), and an IPv4 address
	// can be written as an IPv6 one (::ffff:0:0/96, RFC 4291 section 2.5.5.2).
	addr = addr.WithZone("").Unmap()

	// 2. Judge a NAT64 address by the IPv4 address inside it, which must be
	// public under every rule: RFC 6052 section 3.1 forbids the prefix for
	// any other.
	if nat64.Contains(addr) {
		bytes := addr.As16()
		addr, r = netip.AddrFrom4([4]byte(bytes[12:])), publicRule
	}

	// 3. The floor, which no rule opens.
	if addr.Is6() && !contains(usedIPv6, addr) || contains(floor, addr) {
		return false
	}
	return r == floorRule || !contains(operatorNetwork, addr)
}

// contains reports whether one of ranges holds addr.
func contains(ranges []netip.Prefix, addr netip.Addr) bool {
	return slices.ContainsFunc(ranges, func(p netip.Prefix) bool { return p.Contains(addr) })
}
