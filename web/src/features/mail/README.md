# Mail

Connected accounts and the mail in them, in four folders:

- `connected-accounts/`: the member's Gmail accounts and where each sync stands.
- `conversations/`: the mail sidebar, its places and lists, search, labels, actions and the reading pane's conversation.
  Its [README](conversations/README.md) maps its parts.
- `messages/`: how a conversation and its messages are shown.
- `outgoing-messages/`: what the member sends: the compose window, the reply editor and the Outbox.

## Who draws what

`ConversationView`, in `messages/`, shows a conversation and its messages, and `Reader`, in `conversations/`, puts it in the reading pane.
It takes names, dates and words such as `subjectText` from `conversations/`, so the pane and the list say them alike.
The reply editor is in `outgoing-messages/` (`ReplyProvider`), and `ConversationView` places its pieces.
The Outbox, in `outgoing-messages/`, is drawn as a mail place: its message in `ReadingPane` and `OpenMessage` from `messages/`, its rows and panes from the list's pieces in `conversations/` (`MailPanes`, `SenderAvatar`, `createOpenStore`), so it reads and moves as a conversation does.

## The compose window

`ComposeStore` owns the compose window (`ComposeWindow`), which `_app`'s layout draws.
Three places outside the window open it: the sidebar's Compose (`MailNav`, in `conversations/`), the `/compose` route, and Edit and send in a message's status (`MessageStatus`).

## Known limits

The docked compose window lies over the lower right of the page, and the member minimises it to reach what is under it.
Reopened when a member reports they cannot reach something under it.
