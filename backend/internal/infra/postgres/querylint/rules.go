package main

// The folders of the query files, relative to backend/.
const (
	identityQueries = "internal/identity/identitystore/queries/"
	mailQueries     = "internal/mail/mailstore/queries/"
	kitQueries      = "internal/infra/postgres/queries/"
)

// tableRules are the rules the lint checks the real tree against.
var tableRules = rules{
	// Every table and view the migrations leave, named as they name it, so
	// one in transient with its schema, and its owner: the one query file
	// that may write it. The owner's folder says its area. A view that only a
	// folder owns, e.g. members, is written by no file; it is how one area
	// lets the other read its rows.
	owners: map[string]string{
		"users":                               identityQueries + "account.sql",
		"transient.sessions":                  identityQueries + "session.sql",
		"transient.sign_in_challenges":        identityQueries + "session.sql",
		"user_totp":                           identityQueries + "totp.sql",
		"transient.totp_waiting_backup_codes": identityQueries + "totp.sql",
		"totp_backup_codes":                   identityQueries + "totp.sql",
		"transient.email_verification_links":  identityQueries + "emailverification.sql",
		"transient.password_reset_links":      identityQueries + "passwordreset.sql",
		"registration":                        identityQueries + "registration.sql",
		"transient.registration_links":        identityQueries + "registration.sql",
		"system_email":                        identityQueries + "systememail.sql",
		"system_email_replacements":           identityQueries + "systememail.sql",
		"maintenance":                         identityQueries + "maintenance.sql",
		"restore_notices":                     identityQueries + "restorenotice.sql",
		// What mail may know of a member, over users.
		"members": identityQueries,
		// What mail may know of a session, over sessions.
		"transient.member_sessions": identityQueries,

		"connected_accounts":       mailQueries + "connectedaccount.sql",
		"account_removals":         mailQueries + "connectedaccount.sql",
		"transient.connect_states": mailQueries + "connectedaccount.sql",
		"sync_states":              mailQueries + "mailsync.sql",
		"mailboxes":                mailQueries + "mailsync.sql",
		"messages":                 mailQueries + "mailsync.sql",
		"message_mailboxes":        mailQueries + "mailsync.sql",
		"message_parts":            mailQueries + "messagecontent.sql",
		"conversations":            mailQueries + "conversation.sql",
		"conversation_mailboxes":   mailQueries + "conversation.sql",
		"outgoing_messages":        mailQueries + "outgoingmessage.sql",
		"outgoing_message_keys":    mailQueries + "outgoingmessage.sql",

		"transient.attempts":  kitQueries + "attempts.sql",
		"audit_events":        kitQueries + "auditevents.sql",
		"oldest_program":      kitQueries + "oldestprogram.sql",
		"database_generation": kitQueries + "restore.sql",
		"recorded_restore":    kitQueries + "restore.sql",
	},

	// The tables that hold one row an administrator sets. maintenance is not
	// among them: the session check reads it in session.sql's own statement.
	settingsTables: []string{"registration", "system_email"},

	// The tables that hold a message's content: the text of its parts, its
	// attachments, or its inline images, beyond its headers. Only
	// outgoing_messages does today, in its body; message_parts holds a
	// message's shape and where its bytes are, in the content store.
	contentTables: []string{"outgoing_messages"},
}
