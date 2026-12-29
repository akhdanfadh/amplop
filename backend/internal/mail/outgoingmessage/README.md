# Outgoing messages

`outgoingmessage` sends a member's messages, new ones and replies, from their connected accounts, and keeps what became of each in `outgoing_messages`.
Its one `Service` answers the member's operations (Send Message, Reply to Message, Send Message Again, Dismiss, and the reads), and its step methods are the steps of the job that sends a saved message.
Four other packages do the rest: `mailapi` answers the operations, `mailstore` implements `Storage` on PostgreSQL, `mailjobs` runs the job, and `provider/google` implements `Connector` for Gmail.
The backend README says what an operator sees of [the job](../../../README.md#sending-a-message).

## A message's status

A member's request only saves the message: Gmail is called by the job, never while the member waits.
The message's status is the record of where sending got, and each step reads it before it acts.

```mermaid
stateDiagram-v2
    [*] --> waiting: saved with its job, in one transaction
    waiting --> sending: send message marks it, then calls Gmail
    waiting --> failed: the account or member stopped, Gmail names another address, or give up
    waiting --> unknown: a restore was recorded
    sending --> sent: Gmail answered, or check sent found it
    sending --> failed: Gmail refused it, or its sending limit is reached
    sending --> waiting: Gmail said it was not sent, and the step runs again
    sending --> unknown: check sent cannot tell, or give up
    failed --> [*]: sent again as a copy, or dismissed
    unknown --> [*]: sent again as a copy, or dismissed
    sent --> [*]
```

A disconnect deletes the account's messages, one being sent included, and Gmail keeps what it sent.

After a recorded restore, a message that was waiting at the backup may have reached Gmail since, and nothing in the database says so: the update ends it `unknown`, and its job then sends nothing (`mailstore.EndRestoredSends`).
One that was `sending` needs no such step, as its job looks for it in Sent from the position it noted before the send.
The change is one fixed statement in the update's transaction and not a method of `Service`, which would decide nothing.

## Sent at most once

Gmail's `messages.send` takes no idempotency key, so three parts together keep one message from going out twice:

- `Service.SendPrepared` saves the message `sending` before the request, and a step that finds it `sending` only leaves it for the check.
- `mailstore`'s `UpdateOutgoingMessage` takes the account's lock for every step's write, so two steps of one message decide one after the other.
- `provider/google`'s `Send` reports a request that may have reached Gmail as unanswered: only Gmail's own answer, or no connection at all, says it was not sent.

```mermaid
sequenceDiagram
    participant J as mailjobs
    participant S as Service
    participant D as mailstore
    participant G as provider/google
    J->>S: PrepareSend
    S->>G: Mailbox, for the position the check reads from
    J->>S: SendPrepared
    S->>G: Mailbox, for the address the account sends from now
    S->>D: UpdateOutgoingMessage, waiting to sending
    S->>G: Send, which no stop cancels
    S->>D: UpdateOutgoingMessage, with Gmail's answer
    Note over J,S: unanswered: the run waits, then
    J->>S: CheckSent
    S->>G: FindSent, by X-Amplop-Message-Id
    S->>D: UpdateOutgoingMessage, sent or unknown
    Note over J,S: a step that keeps failing
    J->>S: GiveUpSend, again after a wait until it is saved
```

`TestWorkerCrashDuringSend` holds the whole of it: a worker that crashes with Gmail's answer in flight leaves the message `sending`, and the next one finds it in Sent.

The job's saved names and shapes stay as they are, for the reason beside its step names in `mailjobs/outgoingmessage.go`.
The profile is read twice for each message, once to note Gmail's position and once to check the address, because the position must be saved before the send and DBOS hands a resumed run an earlier step's result however old it is; keeping the position on the message's row would save a read ([#166](https://github.com/akhdanfadh/amplop/issues/166)).

## Without Gmail

`mail.New` builds the one `Service` whatever the settings.
Without a Google client the service refuses every send before it reads or saves anything, so no message waits for a worker that never sends it, while reads and Dismiss go on.
`mailjobs.Register` registers the job, and listens to its queue, only while Gmail is offered, so a message saved before the settings were removed stays queued for a worker that has them.
`TestStartWithoutGmail`, `TestOutgoingMessageWithoutGmail` and `TestRegister` hold the three.
