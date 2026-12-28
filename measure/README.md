# Measuring amplop

What a measurement of amplop needs: a stack filled with made-up mail, always the same for the same numbers.

- The seeding tool, `amplop-seed`, makes that mail.
  Its code is in `backend/cmd/amplop-seed` and `backend/internal/seed`; no release holds it.
- `fetch-enron.sh` downloads the mail whose words the tool uses.
- `commit.sh` prints the checkout's commit, for the tool's build.

## The mail

`amplop-seed fill` makes members, a Gmail account for each, and their messages, with conversations, labels, unread mail, HTML, and attachments.
What it makes of each, and which study each share rests on or why amplop picked it, is in [`mix.go`](../backend/internal/seed/mix.go).
The same numbers give the same mail on every machine, on any day, so two runs can be compared.

- `--size target` makes the size amplop is built for.
- `--size laptop` makes as many members with far less mail each, to try a measurement on any machine first.
- `--members 2 --messages 30000 --gigabytes 3` makes other numbers, the last two for each member; it takes all three options.

`sizes` in [`main.go`](../backend/cmd/amplop-seed/main.go) holds the numbers of the first two.
Content is counted before amplop compresses it.

The words come from the [Enron mail](https://www.cs.cmu.edu/~enron/), a company's mail that a public investigation published: a search index is only as large as real words make it.
It is real people's mail, and its page asks: "please be sensitive to the privacy of the people involved".
The tool takes subjects and message text, and makes up every sender and recipient.
An attached table holds words of that mail too; every other attachment is made-up bytes.
Those words, in a message or a table, still name people, with their addresses and phone numbers, and a seeded stack shows them to whoever has the members' password.
Never put any of them in the repository, an issue, or a record.

## Fill a stack

On a development stack, after `make services-start` and `make db-migrate`:

```sh
make seed SEED="fill --size laptop"
```

It first downloads the archive, 443 MB, into `~/.cache/amplop`; run again after a stop, it goes on.
Start amplop with `make dev` only once the seeding has ended: an account is marked as needing a reconnect just after it is made, and a sync that started in between would fail.

A seeding that was stopped goes on when the same command runs again.
The tool writes only to a new stack or to its own mail: it refuses a database with members it did not make, and other numbers than the stack's.
Only one run works on a stack at a time: a second one is refused until the first has ended.

To seed the stack again, wipe it, start it, and migrate it, all with the same `ENV_FILE`.
The same numbers then replace the old mail's files; for other numbers, the tool asks for the content folder to be deleted too.

## Use the stack

The members are `member1@amplop.example`, `member2@amplop.example`, and so on, all with one password.
`fill` prints it at its end, and it stays in the stack's content folder, `.content/<project name>`, in the file `seed-password`.

There is no administrator: `/setup` makes one, with the setup token, as on any new amplop.
You may add members of your own.

Each account shows that it needs a reconnect, so amplop never syncs it and nothing can be sent from it: its token is a placeholder under the key ID 0, which is no key.
The query of [Encryption keys](../backend/README.md#encryption-keys) that lists the key IDs in use therefore lists a 0 here.

`seed.json`, beside the password, holds the facts of the mail: its numbers, the members' addresses, the commit of the tool that makes it, and a checksum of all of the mail as its last change leaves it.
Two stacks with the same checksum hold the same mail, unless one was stopped on the way or had a backup put back since.
[`facts.go`](../backend/internal/seed/facts.go) says what each field means.
A backup made as the self-hosting guide says holds neither file, so a stack restored onto new volumes has no facts and no saved password.

`amplop-seed change-mail` changes every message, for a measurement of what a change costs, e.g. of a rebuild that finds no message as it was:

```sh
make seed SEED=change-mail
```

It turns around the words of each line of every message's text and adds a word to its subject, and keeps each message's ID and the size of each of its parts.
Stopped, it goes on when it runs again; until it ends, `fill` refuses the stack.
