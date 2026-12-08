package mailjobs

import "amplop/internal/infra/dbosutil"

// Client saves the mail area's jobs for a worker to run, in a caller's
// transaction, on the kit's client. It implements mailstore's Jobs.
type Client struct {
	client *dbosutil.Client
}

// NewClient returns a [Client] saving through client.
func NewClient(client *dbosutil.Client) *Client {
	return &Client{client: client}
}
