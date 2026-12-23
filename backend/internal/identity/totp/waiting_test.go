package totp

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/util/memberid"
)

// The label is part of every saved display copy's encryption: a changed
// one opens no copy saved before it.
func TestCodesOwner(t *testing.T) {
	assert.Equal(t, "totp-backup-codes:42", codesOwner(memberid.From(42)))
}
