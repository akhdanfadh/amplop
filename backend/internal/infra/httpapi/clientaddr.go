package httpapi

import (
	"net/netip"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"
)

// ClientAddr parses the address Gin selected using its proxy rules.
func ClientAddr(ctx huma.Context, addr *netip.Addr) []error {
	parsed, err := netip.ParseAddr(humagin.Unwrap(ctx).ClientIP())
	if err != nil {
		return []error{huma.Error500InternalServerError("Cannot determine the client address.", err)}
	}
	*addr = parsed
	return nil
}
