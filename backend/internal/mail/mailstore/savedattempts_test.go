package mailstore

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// This file alone names where send attempts are saved and what the store
// takes to count one, so the tests stay as they are when that changes.

// sendWindow is the longest window of the send limits, longSendLimit in
// outgoingmessage: an attempt that old no longer counts.
const sendWindow = 24 * time.Hour

// attemptOf returns userID's attempt to send now.
func (o outgoingMessagesTest) attemptOf(userID int64) outgoingmessage.Attempt {
	now := microtime.Now().UTC()
	return outgoingmessage.Attempt{MemberID: memberid.From(userID), Span: attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(sendWindow)}}
}

// saveSendAttempt saves an attempt to send that userID made at at.
func (o outgoingMessagesTest) saveSendAttempt(t *testing.T, userID int64, at time.Time) {
	t.Helper()
	_, err := o.conn.Exec(t.Context(), "INSERT INTO transient.attempts (limit_name, subject, created_at, expires_at) VALUES ('send', $1::bigint::text, $2, $3)", userID, at, at.Add(sendWindow))
	require.NoError(t, err)
}

// countSendAttempts returns how many send attempts are kept for anyone.
func (o outgoingMessagesTest) countSendAttempts(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, o.conn.QueryRow(t.Context(), "SELECT count(*) FROM transient.attempts WHERE limit_name = 'send'").Scan(&count))
	return count
}
