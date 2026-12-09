package main

// The folders of the query files, relative to backend/.
const (
	identityQueries = "internal/identity/identitystore/queries/"
	mailQueries     = "internal/mail/mailstore/queries/"
	kitQueries      = "internal/infra/postgres/queries/"
)

// tableRules are the rules the lint checks the real tree against.
var tableRules = rules{
	// Every table and view the migrations leave, with its owner: the one
	// query file that may write it. The owner's folder says its area. A
	// view that only a folder owns, e.g. members, is written by no file;
	// it is how one area lets the other read its rows.
	owners: map[string]string{
		"users":                     identityQueries + "account.sql",
		"sessions":                  identityQueries + "session.sql",
		"sign_in_attempts":          identityQueries + "session.sql",
		"sign_in_challenges":        identityQueries + "session.sql",
		"user_totp":                 identityQueries + "totp.sql",
		"totp_waiting_backup_codes": identityQueries + "totp.sql",
		"totp_backup_codes":         identityQueries + "totp.sql",
		"totp_attempts":             identityQueries + "totp.sql",
		"email_verification_links":  identityQueries + "emailverification.sql",
		"password_reset_links":      identityQueries + "passwordreset.sql",
		"password_reset_attempts":   identityQueries + "passwordreset.sql",
		"registration":              identityQueries + "registration.sql",
		"registration_links":        identityQueries + "registration.sql",
		"registration_attempts":     identityQueries + "registration.sql",
		"system_email":              identityQueries + "systememail.sql",
		// What mail may know of a member, over users.
		"members": identityQueries,

		"connected_accounts":     mailQueries + "connectedaccounts.sql",
		"account_removals":       mailQueries + "connectedaccounts.sql",
		"connect_states":         mailQueries + "connectstates.sql",
		"sync_states":            mailQueries + "syncstates.sql",
		"mailboxes":              mailQueries + "mailboxes.sql",
		"messages":               mailQueries + "messages.sql",
		"message_mailboxes":      mailQueries + "messages.sql",
		"message_parts":          mailQueries + "messageparts.sql",
		"conversations":          mailQueries + "conversations.sql",
		"conversation_mailboxes": mailQueries + "conversations.sql",
		"outgoing_messages":      mailQueries + "outgoingmessages.sql",
		"outgoing_message_keys":  mailQueries + "outgoingmessages.sql",
		"send_attempts":          mailQueries + "outgoingmessages.sql",

		"audit_events": kitQueries + "auditevents.sql",
	},

	// The tables that hold one row an administrator sets.
	settingsTables: []string{"registration", "system_email"},

	// The tables that hold a message's content: the text of its parts, its
	// attachments, or its inline images, beyond its headers. Only
	// outgoing_messages does today, in its body; message_parts holds a
	// message's shape and where its bytes are, in the content store.
	contentTables: []string{"outgoing_messages"},

	// The findings today's queries are allowed, each a query's file and
	// name and its finding as the lint words it, e.g. "writes users". Each
	// is a write or a read that belongs in the owner's file; once the query
	// moves there, its entry goes, and the lint fails while it stays.
	exceptions: []exception{
		{identityQueries + "registration.sql", "ReadRegistration", "names system_email"},
		{mailQueries + "outgoingmessages.sql", "UpdateConnectedAccountEmail", "writes connected_accounts"},
		{mailQueries + "messagebodies.sql", "MarkMessageBodyFailed", "writes messages"},
	},
}
