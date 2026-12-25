package folder

import (
	"testing"

	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/messagecontenttest"
)

// The store keeps what [messagecontent.Store] promises.
func TestContentContract(t *testing.T) {
	messagecontenttest.TestStore(t, func(t *testing.T) messagecontent.Store { return openStore(t, t.TempDir()) })
}
