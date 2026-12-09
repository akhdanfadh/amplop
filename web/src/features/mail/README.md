# Mail

Connected accounts and the mail in them, in four folders:

- `connected-accounts/`: the member's Gmail accounts and where each sync stands.
- `conversations/`: the mail sidebar, its places and lists, search, labels, actions and the reading pane's conversation.
  Its [README](conversations/README.md) maps its parts.
- `messages/`: how a conversation and its messages are shown.
- `outgoing-messages/`: what the member sends: the compose window, the reply editor and the Outbox.

## Who draws what

The Outbox (`outgoing-messages/`) is drawn as a mail place: its message in `messages/`' `ReadingPane` and `OpenMessage`, its rows and panes from `conversations/`' list pieces (`MailPanes`, `SenderAvatar`, the open store), so it reads and moves as a conversation does.

## The compose window

`ComposeStore` owns the compose window (`ComposeWindow`), which `_app`'s layout draws.
Three places outside the window open it: the sidebar's Compose (`MailNav`, in `conversations/`), the `/compose` route, and Edit and send in a message's status (`MessageStatus`).
