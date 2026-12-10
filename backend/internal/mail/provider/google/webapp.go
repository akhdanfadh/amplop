package google

import (
	"net/url"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/conversation"
)

// ConversationURL returns where Gmail's web app shows row, a conversation
// of source's account: https://mail.google.com/mail/?authuser=<address>#all/<thread>,
// or #spam/ or #trash/ in place of #all/ for a conversation only there. It
// returns empty for an account of another provider.
//
// NOTE: Gmail documents no such address, so it may stop working without
// notice. authuser picks which of the browser's signed-in Google accounts
// opens it, and the fragment names a view and the thread by its Gmail API
// ID.
func (c *Client) ConversationURL(source conversation.Source, row conversation.Conversation) string {
	if source.Provider != connectedaccount.ProviderGmail {
		return ""
	}
	// All mail leaves out Spam and Trash, so a conversation only there
	// opens in its own view.
	view := "all"
	switch {
	case row.InAllMail:
	case row.InSpam:
		view = "spam"
	case row.InTrash:
		view = "trash"
	}
	link := url.URL{
		Scheme:   "https",
		Host:     "mail.google.com",
		Path:     "/mail/",
		RawQuery: url.Values{"authuser": {source.Address}}.Encode(),
		Fragment: view + "/" + source.ThreadID,
	}
	return link.String()
}
