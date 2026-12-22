package connectedaccount_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/provider"
	"amplop/internal/mail/provider/google"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// A client set up for Gmail offers no other provider.
func TestOffers(t *testing.T) {
	// Given a service whose Google client has credentials.
	client := google.New(google.Settings{ClientID: "test-client", ClientSecret: sensitive.NewText("test-secret")}, microtime.Now)
	service := connectedaccount.New(nil, nil, client, microtime.Now)

	// When a caller asks about Gmail and about another provider.
	gmail := service.Offers(provider.Gmail)
	another := service.Offers("another")

	// Then only Gmail is offered.
	assert.True(t, gmail)
	assert.False(t, another)
}
