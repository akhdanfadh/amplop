# Labels

`label` creates, renames, moves, and deletes a member's own labels at their account's provider.
[The words](../conversation/README.md#the-words) says what a label is, beside a place and a mailbox.
The contract's descriptions say what each operation takes, answers, and refuses, and `provider/google/label.go` says what each Gmail call does.

## Why the list after a change is saved whatever happened

The provider stays authoritative: amplop saves only what the provider lists after a change, never the change it asked for, so it shows no label the provider does not have.
It copies only the naming rules whose refusal would come too late or unclear: a blank name, and Gmail's length limits (`ValidateName`, `MaxNameLength`, and the checks in `provider/google/label.go`).
A taken or reserved name is the provider's own refusal.

A change can fail after the provider did part of it, e.g. a rename or a delete reaches each label inside with a call of its own.
`write`'s `DESIGN:` paragraph in `label.go` says why the list after is saved even then, and the gap it accepts.
`mailsync.Service.RefreshMailboxes` saves the list as a sync does, under the sync state's lock: a listed mailbox keeps its ID, and one gone is deleted with its memberships, so every conversation leaves a deleted label at once.
The answer is read after that save, so it shows each name as the provider saved it.

## Accepted gaps

A sync that read the mailboxes before a change and saves after it shows the old ones until the next sync (`write`'s `DESIGN:` paragraph).
An action's list can do the same ([Conversations](../conversation/README.md#accepted-gaps)).

A slow provider can push the list past the reserve, the request's last seconds that the budget leaves for it (`budgetReserve` in `provider`).
The request then answers 503 `service-busy`, and the change shows once a sync lists the mailboxes.

A rename that fails part way leaves the labels it had not reached at the top under their old names, as Gmail shows a label whose parent is gone; the member can move them.
A large label tree can outlast a request; asking again finishes a delete, since a label already gone counts as deleted.

The search index keeps a deleted label's ID on its messages until they change again.
That matches nothing, since a search first checks that each label is the member's.
