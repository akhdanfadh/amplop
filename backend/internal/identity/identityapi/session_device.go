package identityapi

import (
	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
)

// resolveDevice reads the details a new session keeps about its browser:
// the User-Agent header and the address [httpapi.ClientAddr] selects.
// The session feature cleans and cuts them before storage.
func resolveDevice(ctx huma.Context, device *session.Device) []error {
	device.UserAgent = ctx.Header("User-Agent")
	return httpapi.ClientAddr(ctx, &device.Addr)
}
