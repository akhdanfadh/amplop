<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="brand/logo-dark.svg">
    <img alt="amplop" src="brand/logo-light.svg" height="44">
  </picture>
</h1>

A self-hosted webmail client that brings your Gmail accounts into one
inbox, on your own server.

[Try the demo](https://amplop.akhdan.dev/demo/) in your browser, with
made-up mail, or read about amplop at
[amplop.akhdan.dev](https://amplop.akhdan.dev/).

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/screenshots/inbox-dark.png">
  <img alt="amplop's inbox: mail from two Gmail accounts in one list, with a conversation open beside it" src=".github/screenshots/inbox-light.png">
</picture>

amplop is for someone who runs their own server and wants their mail
accounts in one inbox there, for themselves and the people they invite.
It runs on one machine with Docker Compose.

amplop is in early development: Gmail is its only provider so far, and
there is no release yet, so expect breaking changes before 1.0.

## Features

### Mail

- Connect several Gmail accounts and read them in one unified inbox, or
  one account at a time.
- Conversations grouped by thread, with Gmail's labels as mailboxes.
- amplop cleans each message's HTML and shows it in a sandboxed frame.
  Remote images stay blocked until you allow them; attachments download
  and inline images show without asking.
- Archive, mark read or unread, star, report spam, trash, and add or
  remove labels. An action that takes a conversation out of the list,
  acts on several, or changes labels offers Undo.
- Create, rename, nest, and delete labels.
- Search across every connected account.
- Write new messages, reply, and reply all, from any connected account,
  with an Outbox that shows each message's status and sends a failed one
  again.
- Light and dark themes.

### Accounts and security

- First-administrator setup, guarded by a setup token.
- Registration that an administrator opens or closes; new members join
  through an emailed link.
- Email verification and password reset by emailed link.
- Two-factor sign-in with an authenticator app and backup codes, offered
  after sign-in until you turn it on or tell amplop not to ask again.
- A list of your signed-in sessions, where you can end any other one.
- Limits on sign-in attempts and on how fast one client can send
  public write requests.
- Administrators deactivate and reactivate members, and set up and test
  the server's own outgoing email.

### Self-hosting

- One Docker Compose setup that runs everything, with Caddy for HTTPS.
- One Compose file for each release, which names every image it was tested with: an upgrade takes the new file, and going back starts with the one before ([Upgrades](docker/README.md#upgrades)).
  Backup, restore, and administrator recovery have steps of their own.

## Quick start

On a Linux server with Docker and a domain that points at it (see [What you need](docker/README.md#what-you-need)):

```sh
mkdir -p amplop/caddy && cd amplop
curl -fLO https://github.com/akhdanfadh/amplop/releases/latest/download/compose.yaml
curl -fLO https://github.com/akhdanfadh/amplop/releases/latest/download/example.env
curl -fL -o caddy/Caddyfile https://github.com/akhdanfadh/amplop/releases/latest/download/Caddyfile
cp example.env .env && chmod 600 .env
# fill in the empty values in .env, except the optional Gmail ones;
# each says how to generate it. Keep a copy of AMPLOP_ENCRYPTION_KEYS
# off the server, e.g. in a password manager.
docker compose up -d --wait
```

If the last command fails, or does not return, see [When amplop is not ready](docker/README.md#when-amplop-is-not-ready).

Then open `https://<your domain>/setup`, enter `AMPLOP_SETUP_TOKEN`, and create the first administrator.
Empty `AMPLOP_SETUP_TOKEN` in `.env` and run `docker compose up -d` again.

amplop offers Gmail once you add a Google OAuth client of your own, which
[Connecting Gmail](docker/README.md#connecting-gmail) walks through.
Registration, email verification, and password reset send email: before
you use them, set up the server's outgoing email under Settings, System
email.

The [self-hosting guide](docker/README.md) covers every step, upgrades,
backups, and using your own proxy instead of Caddy.

## Limitations

- Gmail is the only provider. IMAP and Outlook are not supported yet.
- Connecting an account copies only its recent mail; older mail does not
  appear in amplop's lists or search.
  [Synchronization](backend/README.md#synchronization) says how far back.
- Search does not look inside attachments or at their names, forgives no
  typo in a short word and a wrong first letter only in a long one, does
  not know other forms of a word or find one by its middle or end, can
  miss a word or an amount typed without a symbol that touches it, e.g.
  a currency sign, finds the text of a very long message only by its
  start, and misses some Japanese and much Thai text. The description of
  Search Conversations in the [API contract](api/generated/openapi.json)
  gives the rules, as does every installation's [API
  reference](#documentation).
- Google restricts the scopes that read Gmail. Each installation uses its
  own Google OAuth client, so members see Google's "Google hasn't verified
  this app" warning when they connect, and Google caps how many accounts
  an unverified installation can connect, as [What Google
  limits](docker/README.md#what-google-limits) explains.
- Sending is basic: you cannot forward, attach files, or save drafts.
  Closing the compose window, after it asks, discards what you wrote.
- Undo works on a whole conversation: undoing a delete (a move to Trash)
  also moves your own replies in that conversation to the inbox.
- amplop checks accounts for new mail on a schedule instead of receiving
  push notifications.
- You cannot change your password while signed in: reset it by email
  instead.
- A member who loses their authenticator and every backup code cannot sign
  in again. Only an administrator can be recovered, as [Administrator
  recovery](docker/README.md#administrator-recovery) says.
- amplop does not encrypt mail at rest. Encrypt the disk that holds
  Docker's volumes, as the [self-hosting
  guide](docker/README.md#message-content) says.

## Roadmap

The [roadmap](https://github.com/users/akhdanfadh/projects/2) shows
what is planned, in order. Each card there is an idea, not a promise.

## How it is built

amplop is a Go server and a React web app, which the server serves,
backed by PostgreSQL and Meilisearch, with message content in a folder,
and run with Docker Compose. The [backend](backend/README.md) and [web
app](web/README.md) docs describe each.

### Notable design decisions

Each links to the section that holds the details.

- The server defines the API and enforces every rule itself, so any
  client gets the same behaviour; the web app's client is generated from
  the server's OpenAPI document. See
  [API contract](AGENTS.md#api-contract).
- Your provider stays the source of truth. amplop keeps a synchronized copy
  in a provider-neutral model shaped after JMAP Mail (RFC 8621), and
  changes that copy only after the provider accepts the change. See
  [Synchronized mail](backend/README.md#synchronized-mail) and
  [Conversations](backend/internal/mail/conversation/README.md).
- Each installation uses its own Google OAuth client, so no amplop service
  sits between your server and Google. See [Connecting
  Gmail](docker/README.md#connecting-gmail).
- Background work runs as DBOS workflows stored in the same PostgreSQL,
  so there is no message broker, and a job saved with a change commits
  with it. See [Background work](backend/README.md#background-work).
- amplop treats every message as untrusted: it sanitizes its HTML and shows
  it in a sandboxed frame with a strict Content-Security-Policy. See
  [Message content](backend/internal/mail/messagecontent/README.md#a-strangers-html).
- Search is a service of its own, Meilisearch, since PostgreSQL's
  full-text search cannot mark a typo match or find Chinese and Japanese
  by part of the text. See [The search
  index](docker/README.md#the-search-index).
- The search index can be rebuilt from PostgreSQL and the stored message
  text, so losing it costs only time. See [Search
  index](backend/README.md#search-index).
- Long-lived secrets in the database are hashed or encrypted, and the
  encryption keys stay in your `.env`, off the database. See [Encryption
  keys](backend/README.md#encryption-keys).

## Documentation

- [Self-hosting guide](docker/README.md): first run, connecting Gmail,
  upgrades, backups, and administrator recovery.
- [Contributing](CONTRIBUTING.md): how work is tracked, setting up a
  development machine, checks, and changing the API.
- [Backend](backend/README.md): the Go server, its API conventions,
  configuration, jobs, and storage.
- [Web app](web/README.md) and its [design rules](web/DESIGN.md).
- [Measuring amplop](measure/README.md): a stack filled with made-up
  mail.
- [Public site](site/README.md): the landing page and the in-browser
  demo at [amplop.akhdan.dev](https://amplop.akhdan.dev/).
- [Icon and logo](brand/README.md): the masters and where they are
  copied.
- Every installation serves its API reference at `/api/v0/docs`; see
  [Security headers](backend/README.md#security-headers) for what that
  page loads.

## Contributing

Questions, ideas, and bug reports are welcome in
[Discussions](https://github.com/akhdanfadh/amplop/discussions). Until
the first release, issues and pull requests come from the maintainer.
[CONTRIBUTING.md](CONTRIBUTING.md) says how work is tracked, and
explains the development setup and what a change must pass.

## Security

Please report vulnerabilities privately, as [SECURITY.md](SECURITY.md)
describes, not in a public issue.

## License

amplop is licensed under the [GNU Affero General Public License,
version 3](LICENSE.txt). If you run a modified version for others over a
network, you must offer them its source.

## About

This project was created for learning and portfolio purposes only. It is
not affiliated with any company, client, or organization. All names,
data, and assets used in this project are fictionalized or sanitized for
public use.
