package apitests

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// A before at Go's zero time, however its offset spells it, is refused at
// its field, as a zero after of the new count is: no conversation is dated
// before it, and the list would otherwise read it as left out.
func TestConversationListZeroBefore(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)

	for _, before := range []string{"0001-01-01T00:00:00Z", "0001-01-01T07:00:00+07:00"} {
		t.Run(before, func(t *testing.T) {
			target := api.URL.JoinPath("/api/v0/conversations")
			target.RawQuery = url.Values{"place": {"inbox"}, "before": {before}}.Encode()
			var problem struct{ Errors []struct{ Location string } }

			getJSON(t, member, target.String(), http.StatusUnprocessableEntity, &problem)

			require.Len(t, problem.Errors, 1)
			assert.Equal(t, "query.before", problem.Errors[0].Location)
		})
	}
}
