package httpapi

import (
	"net/netip"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"
)

// ClientAddr fills addr with the address Gin selected using its proxy
// rules, and returns a 500 error when Gin selected none.
func ClientAddr(ctx huma.Context, addr *netip.Addr) []error {
	selected := selectedAddr(ctx)
	if !selected.IsValid() {
		return []error{huma.Error500InternalServerError("Cannot determine the client address.")}
	}
	*addr = selected
	return nil
}

// selectedAddr returns the address Gin selected using its proxy rules, or
// the zero address when what it selected is not one.
func selectedAddr(ctx huma.Context) netip.Addr {
	addr, err := netip.ParseAddr(humagin.Unwrap(ctx).ClientIP())
	if err != nil {
		return netip.Addr{}
	}
	return addr
}
