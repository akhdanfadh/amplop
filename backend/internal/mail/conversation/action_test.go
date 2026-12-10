package conversation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Star and Mark unread change only the newest message; every other action,
// their opposites too, changes every message.
func TestActionOnNewest(t *testing.T) {
	var onNewest []Action
	for _, action := range Actions {
		if action.OnNewest() {
			onNewest = append(onNewest, action)
		}
	}
	assert.Equal(t, []Action{ActionUnread, ActionStar}, onNewest)
}
