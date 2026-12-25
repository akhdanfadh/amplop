package httpapi

import (
	"net/netip"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"
	"github.com/gin-gonic/gin"
)

// ClientAddr fills addr with the request's client address, and returns a
// 500 error when it has none.
func ClientAddr(ctx huma.Context, addr *netip.Addr) []error {
	selected := selectedAddr(humagin.Unwrap(ctx))
	if !selected.IsValid() {
		return []error{huma.Error500InternalServerError("Cannot determine the client address.")}
	}
	*addr = selected
	return nil
}

// selectedAddr returns the client's address, without a zone: the
// connection's own when that has a zone, and otherwise the one Gin selected
// using its proxy rules. It returns the zero address when Gin selected none.
func selectedAddr(ctx *gin.Context) netip.Addr {
	// A peer whose address has a zone, e.g. a link-local IPv6 one
	// ("fe80::1%eth0"), is the client itself, never a trusted proxy: the
	// address is unique only on its link, which a trusted range cannot name
	// (net/netip, ParsePrefix and Prefix.Contains, treat zones the same way).
	if peer, err := netip.ParseAddrPort(ctx.Request.RemoteAddr); err == nil && peer.Addr().Zone() != "" {
		return peer.Addr().WithZone("")
	}

	addr, err := netip.ParseAddr(ctx.ClientIP())
	if err != nil {
		return netip.Addr{}
	}
	return addr
}
