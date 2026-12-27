package outbound

import (
	_ "embed"
	"encoding/csv"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The registries as IANA publishes them; the package comment says how to
// refresh them.
var (
	//go:embed testdata/iana-ipv4-special-registry-1.csv
	registryIPv4 string
	//go:embed testdata/iana-ipv6-special-registry-1.csv
	registryIPv6 string
)

// reach says which rules let a connection go to an address.
type reach string

const (
	refused reach = "refused by both rules"
	floored reach = "allowed by the floor rule alone"
	allowed reach = "allowed by both rules"
)

// reachOf asks both rules about addr.
func reachOf(addr netip.Addr) reach {
	switch {
	case publicRule.allows(addr) && floorRule.allows(addr):
		return allowed
	case floorRule.allows(addr):
		return floored
	case publicRule.allows(addr):
		return "allowed by the public rule alone"
	}
	return refused
}

// blockReach is what the rules say of a block's first and last address.
type blockReach struct{ first, last reach }

// registryBlocks holds every block of the two registries, as IANA writes it.
var registryBlocks = map[string]blockReach{
	"0.0.0.0/8":          {refused, refused},
	"0.0.0.0/32":         {refused, refused},
	"10.0.0.0/8":         {floored, floored},
	"100.64.0.0/10":      {floored, floored},
	"127.0.0.0/8":        {floored, floored},
	"169.254.0.0/16":     {refused, refused},
	"172.16.0.0/12":      {floored, floored},
	"192.0.0.0/24":       {floored, floored},
	"192.0.0.0/29":       {floored, floored},
	"192.0.0.8/32":       {floored, floored},
	"192.0.0.9/32":       {floored, floored},
	"192.0.0.10/32":      {floored, floored},
	"192.0.0.170/32":     {floored, floored},
	"192.0.0.171/32":     {floored, floored},
	"192.0.2.0/24":       {floored, floored},
	"192.31.196.0/24":    {allowed, allowed},
	"192.52.193.0/24":    {allowed, allowed},
	"192.88.99.0/24":     {floored, floored},
	"192.88.99.2/32":     {floored, floored},
	"192.168.0.0/16":     {floored, floored},
	"192.175.48.0/24":    {allowed, allowed},
	"198.18.0.0/15":      {floored, floored},
	"198.51.100.0/24":    {floored, floored},
	"203.0.113.0/24":     {floored, floored},
	"240.0.0.0/4":        {refused, refused},
	"255.255.255.255/32": {refused, refused},

	"::1/128":           {floored, floored},
	"::/128":            {refused, refused},
	"::ffff:0:0/96":     {refused, refused}, // 0.0.0.0 and 255.255.255.255 inside
	"64:ff9b::/96":      {refused, refused}, // the same two inside
	"64:ff9b:1::/48":    {refused, refused},
	"100::/64":          {refused, refused},
	"100:0:0:1::/64":    {refused, refused},
	"2001::/23":         {refused, floored}, // Teredo is its start
	"2001::/32":         {refused, refused},
	"2001:1::1/128":     {floored, floored},
	"2001:1::2/128":     {floored, floored},
	"2001:1::3/128":     {floored, floored},
	"2001:2::/48":       {floored, floored},
	"2001:3::/32":       {floored, floored},
	"2001:4:112::/48":   {floored, floored},
	"2001:10::/28":      {floored, floored},
	"2001:20::/28":      {floored, floored},
	"2001:30::/28":      {floored, floored},
	"2001:db8::/32":     {floored, floored},
	"2002::/16":         {refused, refused},
	"2620:4f:8000::/48": {allowed, allowed},
	"3fff::/20":         {floored, floored},
	"5f00::/16":         {refused, refused},
	"fc00::/7":          {floored, floored},
	"fe80::/10":         {refused, refused},
}

// Every block IANA lists as special is placed on purpose, and one it calls
// not globally reachable is refused under the public rule.
func TestRegistryBlocks(t *testing.T) {
	// Given the blocks of both registries.
	blocks := append(readRegistry(t, registryIPv4), readRegistry(t, registryIPv6)...)

	listed := map[string]bool{}
	for _, block := range blocks {
		listed[block.text] = true
		t.Run(block.text, func(t *testing.T) {
			want, known := registryBlocks[block.text]
			require.True(t, known, "the registry has a new block, %s: decide which rules allow it, in addresses.go if the tables miss it, and add its row", block.name)

			// When both rules are asked about its first and last address.
			got := blockReach{reachOf(block.prefix.Addr()), reachOf(lastAddress(block.prefix))}

			// Then they answer as its row says, and the public rule keeps to
			// the registry.
			assert.Equal(t, want, got)
			if block.unreachable {
				assert.NotContains(t, []reach{got.first, got.last}, allowed, "IANA calls it not globally reachable")
			}
		})
	}
	for block := range registryBlocks {
		assert.True(t, listed[block], "%s is no longer in a registry: remove its row", block)
	}
}

// registryBlock is one block of a registry.
type registryBlock struct {
	text        string // as IANA writes it, e.g. ::ffff:0:0/96
	prefix      netip.Prefix
	name        string
	unreachable bool // marked not globally reachable
}

// readRegistry returns the blocks of a registry's CSV file.
func readRegistry(t *testing.T, file string) []registryBlock {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(file)).ReadAll()
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	block, name, reachable := slices.Index(rows[0], "Address Block"), slices.Index(rows[0], "Name"), slices.Index(rows[0], "Globally Reachable")
	require.NotContains(t, []int{block, name, reachable}, -1, "the registry's columns changed: %v", rows[0])

	var blocks []registryBlock
	for _, row := range rows[1:] {
		// One row can hold several blocks, and a cell a footnote, e.g.
		// "192.0.0.0/24 [2]" and "False [1]".
		for cell := range strings.SplitSeq(row[block], ",") {
			text, _, _ := strings.Cut(strings.TrimSpace(cell), " ")
			prefix, err := netip.ParsePrefix(text)
			require.NoError(t, err)
			blocks = append(blocks, registryBlock{text: text, prefix: prefix, name: row[name], unreachable: strings.HasPrefix(row[reachable], "False")})
		}
	}
	return blocks
}

// lastAddress returns the last address prefix holds.
func lastAddress(prefix netip.Prefix) netip.Addr {
	bytes := prefix.Addr().AsSlice()
	for bit := prefix.Bits(); bit < len(bytes)*8; bit++ {
		bytes[bit/8] |= 0x80 >> (bit % 8)
	}
	last, _ := netip.AddrFromSlice(bytes)
	return last
}

// What no registry block shows: cloud platforms' own addresses, multicast,
// each written form of an address, ordinary addresses that must work, and
// the addresses just outside the ranges.
func TestRuleAllows(t *testing.T) {
	for _, c := range []struct {
		name string
		addr string
		want reach
	}{
		{"Azure's platform address is refused", "168.63.129.16", refused},
		{"Alibaba Cloud's metadata service is refused", "100.100.100.200", refused},
		{"AWS's metadata service over IPv6 is refused", "fd00:ec2::254", refused},
		{"AWS's EKS Pod Identity Agent over IPv6 is refused", "fd00:ec2::23", refused},
		{"Google Cloud's metadata server over IPv6 is refused", "fd20:ce::254", refused},
		{"Oracle Cloud's metadata service over IPv6 is refused", "fd00:c1::a9fe:a9fe", refused},
		{"Akamai Cloud's metadata service over IPv6 is refused", "fd00:a9fe:a9fe::1", refused},
		{"Scaleway's metadata service over IPv6 is refused", "fd00:42::42", refused},
		{"Podman's address for a rootless container's host is refused", "169.254.1.2", refused},
		{"multicast is refused", "224.0.0.1", refused},
		{"a deprecated site-local address is refused", "fec0::1", refused},
		{"a deprecated IPv4-compatible address is refused", "::7f00:1", refused},

		{"link-local with a zone is refused", "fe80::1%eth0", refused},
		{"unique local with a zone is judged without it", "fd00::1%eth0", floored},
		{"a mapped metadata address is refused", "::ffff:169.254.169.254", refused},
		{"a mapped public address is judged by its IPv4 address", "::ffff:8.8.8.8", allowed},
		{"a metadata address inside NAT64 is refused", "64:ff9b::a9fe:a9fe", refused},
		{"loopback inside NAT64 is refused under every rule", "64:ff9b::7f00:1", refused},
		{"a public address inside NAT64 is judged by its IPv4 address", "64:ff9b::808:808", allowed},

		{"a public IPv4 address is allowed", "8.8.8.8", allowed},
		{"a public IPv6 address is allowed", "2606:4700::1111", allowed},
		{"a private address is allowed under the floor", "10.0.0.1", floored},

		// The edges of the ranges: one too narrow lets a bad address pass, and
		// one too wide refuses a server.
		{"the first address past 0.0.0.0/8 is allowed", "1.0.0.0", allowed},
		{"the last address before 10.0.0.0/8 is allowed", "9.255.255.255", allowed},
		{"the first address past 10.0.0.0/8 is allowed", "11.0.0.0", allowed},
		{"the last address before shared address space is allowed", "100.63.255.255", allowed},
		{"the first address past shared address space is allowed", "100.128.0.0", allowed},
		{"the address before Alibaba Cloud's metadata service is shared address space", "100.100.100.199", floored},
		{"the address after Alibaba Cloud's metadata service is shared address space", "100.100.100.201", floored},
		{"the last address before IPv4 loopback is allowed", "126.255.255.255", allowed},
		{"the first address past IPv4 loopback is allowed", "128.0.0.0", allowed},
		{"the address before Azure's platform address is allowed", "168.63.129.15", allowed},
		{"the address after Azure's platform address is allowed", "168.63.129.17", allowed},
		{"the last address before IPv4 link-local is allowed", "169.253.255.255", allowed},
		{"the first address past IPv4 link-local is allowed", "169.255.0.0", allowed},
		{"the last address before 172.16.0.0/12 is allowed", "172.15.255.255", allowed},
		{"the first address past 172.16.0.0/12 is allowed", "172.32.0.0", allowed},
		{"the first address past the IPv4 protocol assignments is allowed", "192.0.1.0", allowed},
		{"the last address before the former 6to4 relays is allowed", "192.88.98.255", allowed},
		{"the first address past the former 6to4 relays is allowed", "192.88.100.0", allowed},
		{"the last address before 192.168.0.0/16 is allowed", "192.167.255.255", allowed},
		{"the first address past 192.168.0.0/16 is allowed", "192.169.0.0", allowed},
		{"the last address before the benchmarking range is allowed", "198.17.255.255", allowed},
		{"the first address past the benchmarking range is allowed", "198.20.0.0", allowed},
		{"the last address before the documentation range 203.0.113.0/24 is allowed", "203.0.112.255", allowed},
		{"the first address past the documentation range 203.0.113.0/24 is allowed", "203.0.114.0", allowed},
		{"the last address before multicast is allowed", "223.255.255.255", allowed},
		{"the last multicast address is refused", "239.255.255.255", refused},
		{"the first address past the IPv6 protocol assignments is allowed", "2001:200::", allowed},
		{"the block before the documentation range 2001:db8::/32 is allowed", "2001:db7::", allowed},
		{"the block after the documentation range 2001:db8::/32 is allowed", "2001:db9::", allowed},
		{"the first address past 6to4 is allowed", "2003::", allowed},
		{"the first address past the documentation range 3fff::/20 is allowed", "3fff:1000::", allowed},
		{"the address after AWS's metadata service over IPv6 is unique local", "fd00:ec2::255", floored},
		{"the address after Scaleway's metadata service over IPv6 is unique local", "fd00:42::43", floored},
		{"a public address in the upper half of NAT64 is judged by its IPv4 address", "64:ff9b::c01f:c401", allowed},
		{"a public address behind a prefix next to NAT64's is refused", "64:ff9b::1:808:808", refused},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given
			addr := netip.MustParseAddr(c.addr)

			// When
			got := reachOf(addr)

			// Then
			assert.Equal(t, c.want, got)
		})
	}
}

// A guard built without a rule falls to the stricter one.
func TestRuleUnset(t *testing.T) {
	// Given a rule nobody set.
	var unset rule

	// When it is asked about loopback.
	got := unset.allows(netip.MustParseAddr("127.0.0.1"))

	// Then it refuses, as the public rule does.
	assert.False(t, got)
}
