# Self-hosting amplop

This folder runs amplop on one server with Docker Compose: PostgreSQL,
Meilisearch for search, amplop, which updates its database when it
starts, runs its background work, and keeps message content in a volume,
and Caddy for HTTPS.
No amplop image is pulled from a registry: Compose builds it on the server
from this repository, using pinned base images, and runs it beside pinned
PostgreSQL, Meilisearch, and Caddy images.

`compose.dev.yaml` is not part of that: it runs the services amplop is
developed against ([Local services](../CONTRIBUTING.md#local-services)).

Run every command here from this folder, `docker/`.

## What you need

- A Linux server with Docker Engine 28 or newer and its Compose plugin
  (`docker version`, `docker compose version`), plus git. Older engines
  let other machines on the same network segment reach ports published to
  localhost, and before 27 Docker kept IPv6 visitors' addresses only if
  `ip6tables` was turned on by hand.
- A domain, e.g. `amplop.example.com`, whose DNS points at the server.
- Ports 80 and 443 open on TCP, and 443 on UDP for HTTP/3. Caddy gets
  its certificate through them.
- Memory for the search index, which needs its most while it adds mail,
  and more as mailboxes grow. [When memory runs
  short](#when-memory-runs-short) says how to notice too little.
- A direct way from the server to your mail server: amplop's own email
  ignores proxy settings such as `HTTPS_PROXY`.

## First run

1. Get the code and the settings file:

   ```sh
   git clone <repository URL> amplop
   cd amplop/docker
   cp example.env .env && chmod 600 .env
   ```

2. Fill in every empty value in `.env` but the optional Gmail ones, which
   [Connecting Gmail](#connecting-gmail) covers. Each says how to
   generate it.
   Keep a copy of `AMPLOP_ENCRYPTION_KEYS` somewhere other than the server,
   e.g. a password manager: see [Backups](#backups). `AMPLOP_PUBLIC_URL`
   is already filled in from `AMPLOP_DOMAIN`.

3. Start it. The first build takes a few minutes:

   ```sh
   docker compose up -d --build --wait
   ```

   `--wait` returns once amplop serves. `docker compose ps` then shows
   `postgres`, `meilisearch`, and `amplop` as `healthy`, and `caddy`
   running. If the command fails, or does not return, see [When amplop is
   not ready](#when-amplop-is-not-ready).

4. Open `https://<your domain>/setup`, enter `AMPLOP_SETUP_TOKEN`, and
   create the first administrator. amplop signs you in and offers to set
   up two-factor authentication. You can say "Not now": [An administrator
   without two-factor
   authentication](#an-administrator-without-two-factor-authentication)
   says what you then risk.

5. Empty `AMPLOP_SETUP_TOKEN` in `.env` and apply it:

   ```sh
   docker compose up -d
   ```

Logs come from `docker compose logs amplop` (or `caddy`, `postgres`,
`meilisearch`). Every line amplop logs for a request carries its
`request_id`, which the browser also receives in the `X-Request-ID`
header.

## When amplop is not ready

amplop answers from the moment it starts, but serves only once its
database is updated. Until then the website says that amplop is starting
or updating: nothing can be loaded or saved, what a page already shows
stays, and each page goes on by itself once amplop serves. After some
minutes it says that this takes longer than usual, or that amplop isn't
answering, and to ask the administrator to check amplop's log. Two
addresses tell whether amplop runs, and whether it serves:

| Address | Answers 200 | Otherwise |
|---|---|---|
| `/api/v0/health` | while amplop runs, also while it updates its database | no answer, or the proxy's own error, e.g. Caddy's 502 |
| `/api/v0/ready` | while amplop serves | 503 with the problem type `updating` before that, and `stopping` during a [stop delay](#upgrading-several-copies); no answer, or the proxy's own error, while amplop does not run |

Docker's health check asks the second one: `docker compose ps` shows
`amplop` as `health: starting` until it serves, also through a long update,
and `docker compose up -d --wait` returns once it serves. It has no limit
of its own, so a start that hangs keeps it waiting. Ctrl-C ends the wait,
not amplop.

If the site keeps saying one of these, look at the container first:
`docker compose ps amplop`. If it reads `healthy`, amplop serves: look at
what stands in front of it, e.g. a proxy of yours that does not pass
`/api/v0/ready` on. If it lists nothing, amplop does not run:
`docker compose ps -a` shows which service failed, and
`docker compose logs <service>` why. Otherwise amplop's log says why. This
leaves out the requests, e.g. of a page someone loads:

```sh
docker compose logs amplop | grep -v ' msg=request ' | tail -20
```

| The log ends with | What happens | What you do |
|---|---|---|
| `updating the database`, or a `waiting for the migration lock` that no longer repeats, and nothing new for minutes | The update runs, or waits, e.g. for a table that a `pg_dump` still running keeps locked. amplop names the migrations it applied only once all of them have finished. | List what keeps it waiting, as below. If that prints no rows, wait: a migration that rewrites a large table can take long. |
| `waiting for the migration lock`, again and again | Another session holds the lock that lets one update run at a time. `session` names its connection, e.g. `amplop migrate` for another copy's start or the `migrate` command. | Wait until it ends, or end it, as below. |
| `amplop failed`, with `AMPLOP_ENCRYPTION_KEYS lacks` | Secrets in the database were encrypted with a key that `.env` does not have, e.g. after a restore onto a new server or a rotation that dropped the old key. | Add the key to the end of the list, and keep the others; [Encryption keys](../backend/README.md#encryption-keys) says how to tell which saved key the error means. If it is lost for good, copy the `AMPLOP_LOST_KEY_IDS` line from the error into `.env`; the same section says what then has to be set up again. Then run `docker compose up -d`. |
| `amplop failed`, again and again | amplop could not start, and `err` says why. Docker starts it again each time. | Mend the cause, then run `docker compose up -d`: a setting changed in `.env` reaches amplop only so. To stop the tries meanwhile, run `docker compose stop amplop`. |
| `amplop failed`, with `another copy of amplop is still using this database` in `err` | Another copy of amplop is still running on the database you restored. | Stop amplop on every machine, then start it again. If you can't find the copy, the last query below lists each one with its address. One whose machine crashed drops off by itself after about 35 seconds. |
| anything else, and nothing new for minutes | amplop waits for something outside it. | List what keeps it waiting, as below. Then check that `postgres` is `healthy` and, with [a content folder of your own](#message-content), that its disk answers. |

An update that is stopped or fails is safe to start again: the next start
goes on from the last migration that finished.

This lists each session that keeps another waiting and waits for none
itself, and prints no rows when there is none. `amplop migrate` in it is
the update itself, at work while other copies wait for it: let it end. A
dump ends by itself too. To end another session, run
`SELECT pg_terminate_backend(<pid>);` in the same way, with its `pid`:

```sh
docker compose exec -T postgres psql -U amplop amplop -c "SELECT DISTINCT blocker.pid, blocker.application_name, blocker.state, date_trunc('second', now() - blocker.xact_start) AS open_for, left(blocker.query, 40) AS last_query FROM pg_stat_activity AS waiter CROSS JOIN LATERAL unnest(pg_blocking_pids(waiter.pid)) AS blocking(pid) JOIN pg_stat_activity AS blocker ON blocker.pid = blocking.pid WHERE waiter.datname = current_database() AND cardinality(pg_blocking_pids(blocker.pid)) = 0;"
```

What holds the migration lock is not listed for that: a copy asks for the
lock again and again, and PostgreSQL does not count it as waiting. To end
what holds it, e.g. an `amplop migrate` someone started and forgot, run
this. It prints `t` when it ended one, and no rows when nothing held the
lock. An update that ends so is undone up to its last finished migration,
and the waiting copy goes on from there. PostgreSQL knows the lock by a
number, which the library amplop migrates with, Goose, makes from its name:

```sh
docker compose exec -T postgres psql -U amplop amplop -c "SELECT pg_terminate_backend(pid) FROM pg_locks WHERE locktype = 'advisory' AND granted AND objsubid = 1 AND database = (SELECT oid FROM pg_database WHERE datname = current_database()) AND classid = 0 AND objid = crc32('goose'::bytea);"
```

This lists each copy of amplop that runs on the database, by the name and
the address of its connection. Each copy holds a lock for as long as it
runs, whatever name you gave its connections:

```sh
docker compose exec -T postgres psql -U amplop amplop -c "SELECT application_name, client_addr FROM pg_stat_activity JOIN pg_locks USING (pid) WHERE locktype = 'advisory' AND objsubid = 1 AND (classid::bigint << 32 | objid::bigint) = hashtextextended('amplop.copy', 0) AND datname = current_database();"
```

## Connecting Gmail

Members connect their Gmail accounts through a Google OAuth client you
create in your own Google Cloud project. Without one, amplop does not offer
Gmail and everything else works. The project needs no billing account.

1. Open the [Google Cloud console](https://console.cloud.google.com/) and
   create a project, e.g. `amplop`.

2. Turn on the
   [Gmail API](https://console.cloud.google.com/apis/library/gmail.googleapis.com)
   for it. Without it, every connection fails when amplop checks the
   mailbox.

3. Open [Google Auth Platform](https://console.cloud.google.com/auth/overview)
   and click **Get started**. Name the app as members know your
   installation, give your email for support and contact, and choose
   **External** as the audience.

4. Under **Data Access**, click **Add or remove scopes**, add `openid`,
   `.../auth/userinfo.email`, and
   `https://www.googleapis.com/auth/gmail.modify` (under **Manually add
   scopes** if it is not listed), and save.

5. Under **Audience**, click **Publish app**, so the status reads In
   production. Do not submit it for verification; see
   [What Google limits](#what-google-limits).

6. Under **Clients**, click **Create client** and choose **Web
   application**. Add one **Authorized redirect URI**: `AMPLOP_PUBLIC_URL`
   followed by `/api/v0/connected-accounts/google/callback`, e.g.
   `https://amplop.example.com/api/v0/connected-accounts/google/callback`.
   It must match exactly, port included. Leave **Authorized JavaScript
   origins** empty. Click **Create**, then **Download JSON** at once:
   Google shows the secret only this time.

7. Put the client ID and secret in `.env` as `AMPLOP_GOOGLE_CLIENT_ID` and
   `AMPLOP_GOOGLE_CLIENT_SECRET`, and apply them:

   ```sh
   docker compose up -d
   ```

   Set both or neither: one alone stops amplop at startup.

Members then connect their accounts on the Connected accounts page, which
every page links once they sign in.

Google can take from five minutes to a few hours to apply a new redirect
URI; until then, connecting ends on Google's `redirect_uri_mismatch` page.
If `AMPLOP_PUBLIC_URL` changes, change the redirect URI to match.

To replace a lost or leaked secret, open the client under **Clients**,
click **Add secret**, put the new secret in `.env`, and run
`docker compose up -d`. Then disable and delete the old secret there.

### What Google limits

Every Gmail scope that reads mail is restricted, so members see Google's
"Google hasn't verified this app" warning when they connect, and continue
past it. Removing the warning needs Google's verification of restricted
scopes, including a security assessment, which each installation would
have to pass for itself. Until then, the project can connect at most 100
Google accounts in total.

Leave the app In production rather than Testing. In Testing, only the
test users you list can connect, and Google ends each refresh token after
seven days, so every account would need reconnecting weekly.

Give each stack its own client, e.g. one for this server and another for
a trial: Google keeps at most 100 refresh tokens per Google account and
client and silently ends the oldest, so connecting the same Google
account again and again elsewhere could end this server's connection to
it.

Google also limits how much amplop may ask of Gmail. To see whether a
limit stopped amplop, search its log for Google's answer:

```sh
docker compose logs amplop | grep 'gmail api:'
```

- **Each Google account's requests** (`gmail api: 403
  userRateLimitExceeded`, `403 rateLimitExceeded`, or a `429`). amplop
  fetches mail below [Google's limit per
  minute](https://developers.google.com/workspace/gmail/api/reference/quota)
  and tries again when it meets a limit, so members usually only get
  mail a little later. It passes by itself, though a `429` can last some
  hours.
- **The whole project, per day** (`gmail api: 403 dailyLimitExceeded`).
  A project has a daily quota only if [its owner set
  one](https://developers.google.com/workspace/gmail/api/guides/handle-errors).
  Once it is used up, every member is affected until midnight Pacific
  Time: new mail stops arriving, sending fails, archiving, starring or
  moving a conversation fails, no account can be connected, and opening
  a message or an attachment amplop has not stored yet, or changing a
  label, says that the mail provider is not answering right now. Raise
  the quota of your Google Cloud project under
  [Quotas](https://console.cloud.google.com/apis/api/gmail.googleapis.com/quotas);
  Google may ask for a billing account first.
- **Each account's sending, per day.** Gmail limits [how much an account
  sends in a day](https://support.google.com/mail/answer/22839). A
  message past it fails, and the member reads that the account reached
  Gmail's daily sending limit. The log says only `outgoing message` with
  `status=failed`. You cannot raise this limit.

Not every limit amplop meets is in the log. One that passes within
seconds, while amplop tries again, may not be. A message past the
sending limit logs only the line above.

## Roles

amplop does two things: it answers requests (the website and its API),
and it does background work, e.g. syncing Gmail, sending its own email,
and keeping search up to date. Each running amplop process is a copy,
and `AMPLOP_ROLE` says what a copy does:

- `all`, the default: both, for one machine. This stack runs one, the
  `amplop` container.
- `api`: only requests. Any number of these can run, and they need no
  name.
- `worker`: only background work.

A copy that runs background work (`all` or `worker`) does it under a
name, `AMPLOP_WORKER_NAME`, which defaults to `worker`. The database
keeps the work, and a copy that starts under a name resumes what an
earlier copy under that name left unfinished. [Run the
server](../backend/README.md#run-the-server) says more about the roles,
and [Background work](../backend/README.md#background-work) about the
work.

Restarting or replacing the `amplop` container is safe: work it left
unfinished resumes when it starts again, from the step that had not
finished, so a step can run twice. Do not scale it, e.g. with
`docker compose up --scale amplop=2`: both copies would share one name,
so the second refuses to start, with an error naming it, and Docker's
restart policy keeps restarting it. One copy runs many jobs at once.

A layout with several copies, e.g. more `api` copies on other machines,
is yours to build; [Which worker resumes
what](../backend/README.md#which-worker-resumes-what) gives its rules.
What you act on there:

- Give every copy the same settings as this stack's `amplop`, e.g. the
  encryption keys and the Google client, except
  `AMPLOP_TRUSTED_PROXIES`, which names the proxy in front of each
  copy. One copy that runs background work without the Google client
  deletes the shared Gmail sync schedule, so scheduled sync stops for
  every member until a copy that has the client starts again.
- Between machines, this stack's settings encrypt nothing:
  `AMPLOP_DATABASE_URL` has `sslmode=disable`, `AMPLOP_MEILISEARCH_URL` is
  an `http` address, and a copy answers its proxy over plain HTTP. These
  connections carry members' mail, the second one Meilisearch's master
  key too, and the last one members' passwords and session cookies. Keep
  them on a private network, or encrypt them. Once PostgreSQL and
  Meilisearch each have a certificate that amplop's container trusts,
  which this stack does not set up, amplop takes `sslmode=verify-full` in
  the first and an `https` address as the second. The third goes through a
  tunnel, e.g. WireGuard.
- Give every copy, whatever its role, the same content folder. On
  several machines that is one network mount at
  `/var/lib/amplop/content` in each container; [Message
  content](#message-content) says what the mount must do.
- Give each copy that runs background work its own
  `AMPLOP_WORKER_NAME`, and keep it across restarts. This stack's
  container uses the default, `worker`.
- Replace a copy that runs background work by stopping the old one
  first. A new copy under the same name refuses to start while the old
  one runs; if Docker restarts it, it keeps trying until the old one
  stops. [Upgrading several copies](#upgrading-several-copies) gives the
  order for all of them.
- A copy that ran background work and is removed for good leaves the
  work it had started unfinished. To finish it, run one copy in the
  role `worker` under the removed copy's name, here `worker-2`. Setting
  `AMPLOP_ROLE` and `AMPLOP_WORKER_NAME` in `.env` does not reach the
  container; this passes them:

  ```sh
  docker compose run --rm -e AMPLOP_ROLE=worker -e AMPLOP_WORKER_NAME=worker-2 amplop
  ```

  That copy also takes new work under the name, so stop it with
  Ctrl+C, [count what is still
  pending](../backend/README.md#which-worker-resumes-what), and run it
  again until a stop leaves nothing.

- A connection pooler between amplop and PostgreSQL, e.g. PgBouncer,
  must run in [session
  mode](../backend/README.md#which-worker-resumes-what), which keeps
  one PostgreSQL session for each of amplop's connections: the locks a
  copy holds, on its name and as a sign that it runs, each belong to a
  session.
- Every copy's connection pools count against PostgreSQL's
  `max_connections`, 100 in this stack; [Scaling](../backend/README.md#scaling)
  gives their sizes.
- If the machine running a copy that runs background work dies or loses its network, a new copy under its name is refused until PostgreSQL ends that copy's session, about half a minute later, or, rarely, about a quarter of an hour when PostgreSQL runs on macOS or a BSD.
  Behind a pooler, the
  pooler's own connection to the machine decides. Once you are sure the
  machine is gone, this ends the session holding the name `worker-2` at
  once. It prints `t` when it ended one, and no rows when nothing held
  the name:

  ```sh
  docker compose exec -T postgres psql -U amplop amplop -c "WITH lock AS (SELECT hashtextextended('amplop.worker-name:worker-2', 0) AS key) SELECT pg_terminate_backend(pid) FROM pg_locks, lock WHERE locktype = 'advisory' AND objsubid = 1 AND database = (SELECT oid FROM pg_database WHERE datname = current_database()) AND classid::bigint = (key >> 32) & 4294967295 AND objid::bigint = key & 4294967295;"
  ```

### Upgrading several copies

Copies replaced in this order keep the site up through an upgrade, if
another copy that answers requests is ready whenever one stops. Only step 3
can interrupt it, for seconds, when the release changes PostgreSQL or Caddy.
Background work pauses while the copies that run it are replaced.

Name the services in each command, as below, where `worker` and `api-1`
stand for your copies. `docker compose up -d` with no name replaces every
container on that machine that the release or a changed setting affects,
all copies at once. That holds too when a copy fails and you start it
again.

Before you stop or replace a copy that answers requests, give your proxy
time to find the others ready: its interval times the good checks it wants,
and the time it gives a copy to answer, 2 seconds with the Caddy lines
below. Until then it may send nothing to a copy that was just replaced, and
a proxy that was replaced itself may not know yet which copies are ready.

1. Take a [backup](#backups).
2. Get the new release on every machine that runs a part of amplop, and
   build its image where a copy runs. A copy that runs keeps the image it
   started with:

   ```sh
   git pull
   docker tag amplop:local amplop:previous
   docker compose build
   ```

   The second line keeps the old image, to go back to: skip it if you build
   again before every copy runs the new release. A machine without a copy
   needs only the first.

   Then update the database, once, on a machine where you built the image,
   while every old copy serves:

   ```sh
   docker compose run --rm --no-deps amplop migrate
   ```

   It prints nothing while a migration runs. If that takes long, [list
   what keeps it waiting](#when-amplop-is-not-ready). `--no-deps` keeps
   Compose from replacing PostgreSQL already now.
3. Replace the services the copies need, and Caddy, at a quiet moment: the
   old copies serve on until then.

   ```sh
   docker compose up -d --no-deps --wait postgres meilisearch caddy
   ```

   On each machine, name only those it runs, as `docker compose ps` lists
   them: naming one you turned off, e.g. `caddy` with a proxy of your own,
   starts it. Keep `--no-deps`: without it, Compose replaces every copy
   along with Caddy.

   What the release did not change stays as it is. A new PostgreSQL makes
   every copy fail until it is back. Meanwhile every copy ends with
   `amplop failed` in its log, perhaps more than once, and starts again by
   itself. A new Caddy closes the site for a moment. While a new
   Meilisearch starts, only search fails, and until it
   has converted its data, search can miss new mail.

   These go before the copies, so that no new copy meets an older
   Meilisearch than the one it was tested with. If the command fails, go no
   further: `docker compose logs <service>` shows why.

   - PostgreSQL or Caddy: check out the previous commit and run the command
     again with only that name. The old copies then serve again.
   - A Meilisearch that keeps restarting: delete its volume as
     [Upgrades](#upgrades) shows, but not with its last command,
     `./upgrade.sh`, which replaces all copies at once. Run this step's
     command again instead, then
     `docker compose exec worker amplop rebuild-search`.
4. Replace the copies that run background work, all together: stop all the
   old ones, on every machine, then start the new ones, each under its old
   name.

   ```sh
   docker compose stop worker
   docker compose up -d --wait worker
   ```

   They go before the `api` copies, and together, so that no old copy meets
   work a new one saved. Copies in the role `all` run background work and
   answer requests, so without a copy in the role `api` nobody can use the
   site meanwhile.
5. Replace the `api` copies one at a time, each once `docker compose ps`,
   on every machine that runs one, shows the others `healthy`, and after
   the wait for the proxy:

   ```sh
   docker compose up -d --wait api-1
   ```

If a new copy does not become [ready](#when-amplop-is-not-ready), its log
says why. To go back, give the old image its name again and repeat the step
that failed: in step 4 for all copies that run background work, in step 5
for that copy.

```sh
docker tag amplop:previous amplop:local
docker compose up -d --wait worker
```

The old release runs on the updated database. But each `docker compose up`
on this machine now starts the old release, also in place of a copy you
already replaced, and does not say so. Before you go on with the upgrade,
run `docker compose build` again.

The nightly rebuild then brings the [search index](#the-search-index) to
what the new release writes. To do that at once, run
`amplop rebuild-search` in one copy, in any role, while a copy that runs
background work is up.

Upgrade by one release at a time, and finish one upgrade before the next.

For no request to fail but in step 3, the proxy in front of the copies that
answer requests does what [any proxy of your own
must](#using-your-own-proxy-instead-of-caddy), and also must:

- ask each copy for `/api/v0/ready` every few seconds, send requests only
  to a copy that answers 200, and judge a copy by nothing else: a visitor
  can make requests fail on purpose;
- send a request to another copy when it cannot connect to the first;
- keep each browser on one copy, e.g. by a cookie, for as long as that
  copy is ready. Each copy serves only its own release's web app, so a
  page from a new copy does not find its files on an old one.

The free edition of nginx cannot do the first: it learns that a copy is not
ready only from requests that fail, so some can fail during an upgrade.

Caddy does all three with this in place of the line
`reverse_proxy amplop:8080` in its [Caddyfile](#changing-the-caddyfile),
where `api-1` and `api-2` are the names or addresses it reaches your copies
at:

```caddyfile
	reverse_proxy api-1:8080 api-2:8080 {
		# Asks each copy every second whether it is ready, and leaves out one
		# that is not, or takes over a second to say so.
		health_uri /api/v0/ready
		health_interval 1s
		health_timeout 1s
		# Keeps a request that cannot reach its copy until a check has found
		# that copy gone, then sends it to another.
		lb_try_duration 5s
		# Keeps each browser on one copy.
		lb_policy cookie
	}
```

So leave out Caddy's `fail_duration`, which its documentation offers for
leaving out a copy that fails: with it, one failed request takes a copy out
for a while.

When every copy has failed its last check, e.g. while all copies start
together, Caddy keeps each request for up to 5 seconds, and then answers
with an error of its own, 502 or 503, if no copy became ready.

A copy that stops finishes the requests it has and closes every other
connection at once. Something a member saves at that moment can reach a
closed connection and fail, since a proxy must not send it twice. To close
that gap, set `AMPLOP_STOP_DELAY` in the `environment` of each copy that
answers requests, since `.env` alone does not reach the container. Make it a
little more than your proxy needs to notice that a copy is not ready: its
interval times the failed checks it wants, and the time it gives a copy to
answer, e.g. `5s` with the Caddy lines above. A copy told to stop then
answers 503 at `/api/v0/ready` and serves on for that long, before the stop
itself. The delay comes on top of the time a stop takes: raise
`stop_grace_period` by as much, or Docker kills the copy while it still
answers. With one copy, or on a `worker`, a delay gains nothing.

## The search index

`meilisearch` runs [Meilisearch](https://www.meilisearch.com) Community
Edition, the search index: it holds a copy of members' messages for
search, which amplop keeps in step with their mail and searches when a
member does. It has no published port and
sits on the internal network with PostgreSQL, so the internet and Caddy
cannot reach it. Apart from its health check, it answers only requests
with a valid key: `AMPLOP_MEILISEARCH_KEY`, its master key, or a key made
from it. Meilisearch's anonymous usage reports are turned off.

It is a service of its own because the full-text search of PostgreSQL,
which amplop already runs, cannot do two things search needs: mark a word
that matched despite a typo, in the text around it, and find Chinese and
Japanese by part of the text. The price is memory, disk space, and a
second copy of the mail to keep in step.
[#27](https://github.com/akhdanfadh/amplop/issues/27) has the
measurements, and the alternatives inside PostgreSQL.

amplop needs the index's address and key but not Meilisearch itself to
start. It sends the index's settings each time it starts, without
waiting for them, and while Meilisearch does not accept them,
`docker compose logs amplop` shows each failed attempt, and amplop tries
again ([Background work](../backend/README.md#background-work)). While
Meilisearch is down, searching answers that search is unavailable and
the rest of amplop works.

Everything in it comes from the database and the stored text of
messages, so its volume needs no [backup](#backups). The index is
rebuilt from them instead: each member's messages are written again,
and documents of messages the database no longer has are removed. The
rebuild changes nothing in members' Gmail and fetches nothing from it,
and search keeps working while it runs, though it may miss mail until
it ends. A rebuild runs:

- after every upgrade with `upgrade.sh`, so the index holds what the new
  release writes, including after a return to an earlier commit;
- every night at 03:00 UTC, from amplop's background work, which tries
  to repair what it could not keep in step, e.g. while Meilisearch was
  down for longer than amplop keeps trying; a night amplop was stopped
  is not made up, but when the machine slept through the hour with amplop
  running, one rebuild usually starts as it wakes, and a rebuild that
  fails leaves the repair to a later one;
- when you run it: after a [restore](#backups), as its steps show, or
  whenever search seems to miss mail.

```sh
docker compose exec amplop amplop rebuild-search
```

The command asks amplop's background work to rebuild every member's
index, waits until it has, and prints what it did. It exits with an
error naming the members whose rebuild failed, and
`docker compose logs amplop` shows why. It also exits with an error when
the rebuild outlasts the command's wait, e.g. because Meilisearch answers
but applies nothing, and each member's rebuild keeps trying; the rebuild
then goes on in the background. Running it again is safe, and queues
another rebuild.
Members' indexes are rebuilt one after another, and a member's new mail
reaches search once their own rebuild ends.

### When memory runs short

Meilisearch keeps the part of the index in use in the system's file cache,
and the larger the mailboxes, the more of it. With too little memory,
searches get slow first. Searches that take seconds, or a page that says
search isn't answering, while nothing restarts, mean that this part no
longer fits in memory: more memory helps.

If the server runs out all the same, or the limit you set below is too
low, Linux kills Meilisearch, Docker starts it again, and it takes up the
same mail:

- `docker compose ps -a` shows `meilisearch` as `Restarting (137)`, or as
  up for only a few seconds, each time you look;
- `docker compose logs meilisearch` gives no reason;
- search is unavailable, or answers now and then without new mail.

`Restarting (135)` is a full disk instead: `df -h` shows it, and the
kernel's log below names no process killed for memory. Meilisearch goes on
by itself once there is room; until then search is unavailable for
everyone.

If the server itself is out of memory, Linux picks which process to kill,
and it can belong to another service, e.g. the database. The kernel's log
names each one it killed:

```sh
sudo journalctl -k -b all | grep -i 'out of memory'
```

Give the server more memory, or raise the limit you set below and run
`docker compose up -d`. Meilisearch then finishes by itself. Mail amplop
gave up on meanwhile reaches search with the next
[rebuild](#the-search-index), at night or when you run it. Run it only
once `meilisearch` stays up: before that, the command waits a long time
and then fails.

This stack sets no limit, as the right one depends on your members'
mailboxes. To keep Meilisearch from taking memory the rest of the server
needs, set one in `compose.override.yaml`, which Compose and `upgrade.sh`
read by themselves, and run `docker compose up -d`:

```yaml
services:
  meilisearch:
    mem_limit: 2g
```

`2g` is an example. The limit also counts the part of the index the system
keeps in memory, so a low one makes searches slow, and one too low for
what Meilisearch needs besides causes the restarts above. Meilisearch's
own `MEILI_MAX_INDEXING_MEMORY` is no replacement: it can use more than
that.

## Upgrades

Take a [backup](#backups) first: migrations have no undo. Then:

```sh
git pull
./upgrade.sh
```

`upgrade.sh` builds a candidate image, runs the new migrations with it
while the old container keeps serving, and only then switches the image:
it replaces the `amplop` container and waits until the new one is
healthy, and gives up on one that takes minutes. Background work and the
site pause together while the container restarts, about two seconds when
nothing is running, longer while running jobs and requests stop
([Timeouts and shutdown](../backend/README.md#timeouts-and-shutdown)),
and the new copy resumes what the old one left unfinished. Last, it
[rebuilds the search index](#the-search-index) with the new release. The
script exits with an error if anything fails:

- If the build or a migration fails, the old container keeps running on
  the old image. Fix the cause, or check out the previous commit, and run
  `./upgrade.sh` again.
- If a service that does not run the amplop image, e.g. `meilisearch`,
  does not become healthy, the script stops before switching the image,
  and the old container keeps running: the previous image would not
  repair it. The script starts all of them first, except Caddy, which
  starts with amplop. `docker compose logs <service>` shows why one failed.
- If the new release does not become healthy, the script prints the
  last lines of amplop's log, which show why amplop failed, if it did:
  starting the previous image replaces that container and its log.
  Then it starts the previous image, on the migrated database. If that
  image is older than the release before the new one, and one of amplop's
  own migration files came between them, it refuses the database, and
  `docker compose logs amplop` names the oldest release to start. If the
  previous image does not serve either, the script says so, and
  `docker compose ps -a` shows which service is not healthy. Messages
  the new release indexed before it was replaced keep its way of indexing
  them until the nightly rebuild, or until you run the rebuild.
- If the rebuild fails, the new release keeps running: the previous image
  would not undo it. Fix the cause, then run the rebuild again.

It takes the same arguments as `docker compose`, e.g. `./upgrade.sh
--env-file .env.trial`, but refuses Compose's `--dry-run`: switching the
image happens outside Compose, so a dry run would still do it. It
removes every container of the project that the Compose files it reads do
not define, e.g. the `worker` of an earlier `compose.yaml`, so pass it
every `-f` file you pass `docker compose`.

`upgrade.bats`, which `make check-scripts` runs as part of `make check`,
runs the script against a fake `docker` (`testdata/fake-docker`) that
records each call, answers only the questions the script should ask,
and fails the ones a test names, so a change that breaks the order, the
rollback, or a safety check fails there; what Docker does with each call
is a trial stack's to check.

Avoid `docker compose up -d --build`, which looks like a shortcut. It
removes the old container before the new one updates the database, so
nobody can use the site until the update ends, nor after a failing one
until it is fixed ([When amplop is not ready](#when-amplop-is-not-ready)),
and it does not rebuild the search index. It also keeps the container of a
service `compose.yaml` no longer has, e.g. an earlier version's `worker`.
That container holds the name `amplop` runs its background work under, so
`amplop` refuses to start and the site stays down until you run
`./upgrade.sh`, which removes it.

When an upgrade brings a newer Meilisearch, it converts the search index
once it starts. An older Meilisearch cannot open what a newer one wrote, so
after going back to a commit with an older one, `meilisearch` keeps
restarting and `upgrade.sh` stops there. A conversion can also fail:
Meilisearch then keeps restarting too, or it runs, but the rebuild at the
script's end does not finish and `docker compose logs amplop` shows
`Meilisearch did not apply task` again and again, or search fails or misses
mail. In each case stop the script if it still runs, delete the search
volume, which holds only [copies](#the-search-index), and run the script
again, which fills a new one. The log line names the member's index, whose
name ends in their user ID. Once or twice for each member is no failure:
after an upgrade Meilisearch may work through all mail again, which can
take that long and ends by itself.

```sh
docker compose rm --stop --force meilisearch
docker volume rm amplop_meilisearch
./upgrade.sh
```

Its rebuild may first wait some minutes for an earlier one that is
between two tries.

An install from before the first release cannot be upgraded to it, and a
backup of it cannot be restored into it: its database has other tables and
another locale. Its Compose project is named `amplop-deploy`, and the new
one, `amplop`, cannot start beside it. Remove it with its data, then start
at [First run](#first-run) with the `.env` you have:

```sh
docker compose -p amplop-deploy down -v
docker volume ls --filter label=com.docker.compose.project=amplop-deploy
```

The second line lists what is left, e.g. a search index from an earlier
version, which holds a copy of members' mail: delete each with
`docker volume rm`.

After a migration, the release before the new one can run on the new
schema, during an upgrade and after the rollback above. Every migration
must therefore keep the previous release working: add tables and columns,
and remove old ones only in a later release. After a rollback, the
previous release also runs beside the search settings the new one sent, so
those too only add what the new release needs, and remove nothing the
previous one uses. Background work a release left unfinished resumes in
the next one, so it must keep working across releases too.

## Backups

A backup has three parts: the database, the message content, and the
encryption keys. Keep the keys apart from the other two.

The database: dump it with PostgreSQL's own tool, into a folder outside
this checkout that only you can read:

```sh
mkdir -p ~/amplop-backups
(umask 077; docker compose exec -T postgres pg_dump -U amplop --format=custom --exclude-table-data='transient.*' amplop > ~/amplop-backups/amplop-$(date +%F).dump)
```

`--exclude-table-data` leaves out what ends by itself: sessions,
unfinished sign-ins, emailed links, unfinished connections, backup codes
nobody has confirmed yet, and the counts behind amplop's
[limits](#limits). So a restore signs everyone out and ends every link
sent before it, an unfinished two-factor setup starts again, and a session
someone ended stays ended.

The [message content](#message-content): copy its files after the dump,
while amplop runs or not. amplop saves a file before the row that names
it, so the copy then holds what the dump names, but for mail deleted in
between. The files are compressed already. The copy is not encrypted:
whoever has it can read the mail in it, so keep it on an encrypted disk.

```sh
(umask 077; docker compose cp amplop:/var/lib/amplop/content/amplop-content/synced - > ~/amplop-backups/amplop-content-$(date +%F).tar)
```

The encryption keys: `AMPLOP_ENCRYPTION_KEYS` from `.env`. They decrypt
the TOTP secrets, the backup codes shown during a two-factor enrollment,
the system email password, and connected Gmail accounts' refresh tokens
stored in the database, so a stolen dump alone reveals none of them, and a
restore needs every key its rows use. Store them elsewhere, e.g. in a
password manager, and update that copy when you rotate keys.

To restore, stop Caddy, and amplop on every machine, load the dump, tell
amplop about it with `record-restore`, put the content back, start amplop
without Caddy, [rebuild the search index](#the-search-index) from both, and
only then start the rest.
Starting amplop also starts the database and the search index. Stop it
first in any case: a running amplop keeps using the content folder it
opened, even after another took its place. Only Caddy reaches amplop from
outside, so the site stays closed until the rest starts. With [your own
proxy](#using-your-own-proxy-instead-of-caddy) it does not: close your
proxy's route to amplop before the first step, as the comment in the
steps says.
`--single-transaction` makes the restore all or nothing: on any error it
stops and leaves the database as it was. The dump holds background work
as it stood when it was taken, also what ended since. `record-restore`
tells amplop so, and the next start settles that work: a message that was
waiting is not sent, since it may have gone out already, and its sender
finds it in the Outbox; a password reset link that was waiting is not
mailed; and the rest goes on.

```sh
# With your own proxy: first close its route to amplop, e.g. turn off
# amplop's server block in nginx and reload nginx. Open it again once
# the line with `rebuild-search` below has succeeded.
docker compose stop caddy amplop &&
docker compose exec -T postgres pg_restore -U amplop -d amplop --clean --if-exists --no-owner --single-transaction < ~/amplop-backups/amplop-2026-11-01.dump &&
docker compose run --rm --no-deps amplop record-restore &&
docker compose cp -a - amplop:/var/lib/amplop/content/amplop-content < ~/amplop-backups/amplop-content-2026-11-01.tar &&
docker compose up -d --wait amplop
```

Passwords and two-factor authentication are again what they were when the
backup was made. If someone else may know an administrator's password from
then, or if you ran [`recover-admin`](#administrator-recovery) since the
backup, replace it now, before the site opens:
`docker compose exec amplop amplop recover-admin admin@example.com`. If you
used `--remove-system-email` since the backup, do step 1 of [When system
email changes](#when-system-email-changes) now instead, and its other steps
once the site is open: the backup can hold what they undid. Then rebuild the
search index and start the rest:

```sh
docker compose exec -T amplop amplop rebuild-search && docker compose up -d
```

A line that fails ends its block there. Mend the cause, then go on from
the line that failed, and run the second block only once the first has
succeeded.

amplop is now under maintenance: its background work runs, but only
administrators can sign in, and nobody can create an account or reset a
password. Sign in as an administrator, and follow "See what to check" at the
top of the page. It leads to Members, Registration, and System email, which
are as they were when the backup was made. Once they are as you want them,
press End maintenance there, which asks for your password. Or end it from
the host, which asks for none:

```sh
docker compose exec -T amplop amplop end-maintenance
```

If the command with `--wait` fails, or does not return, see [When amplop is
not ready](#when-amplop-is-not-ready). Where that section says
`docker compose up -d`, run `docker compose up -d --wait amplop` here:
without the name it also starts Caddy, and the site must stay closed until
the rebuild.

The index still holds what changed after the dump was made, including
the index of anyone who registered since. The restored database gives
their user ID to the next person who registers, so the site stays closed
until the rebuild has removed it: the line with `rebuild-search` starts
the rest only if the rebuild succeeds. If it fails, fix the cause and run
that line again. When it says that it stopped waiting, [the rebuild goes
on](#the-search-index): run the line again. It rebuilds every member's
index once more, and starts the rest when that succeeds.

On a new server, put the old server's `AMPLOP_ENCRYPTION_KEYS` in `.env`,
and load the dump before amplop first starts: a dump of an older release
does not load over a newer release's tables. With your own proxy, close its
route to amplop first here too.

```sh
docker compose up -d --wait postgres &&
docker compose exec -T postgres pg_restore -U amplop -d amplop --clean --if-exists --no-owner --single-transaction < ~/amplop-backups/amplop-2026-11-01.dump &&
docker compose run --rm --no-deps --build amplop record-restore &&
docker compose up -d --build --wait amplop
```

A line that fails ends these steps too: mend the cause, then go on from
that line. The last line brings the database up to this release and
makes the content folder. If it fails, or does not return, see [When
amplop is not ready](#when-amplop-is-not-ready), with the same change as
above. amplop then warns that the content folder is empty, which is
right at this point. Then follow the steps above without the
`pg_restore` and `record-restore` lines.

Use the same `AMPLOP_ENCRYPTION_KEYS` as when the dump was made. Without a
key that the dump's secrets need, amplop refuses to start and names it. The
`caddy-data` volume needs no backup: Caddy requests new certificates if
it is empty. Nor does Meilisearch's: the rebuild above refills it. Leave it
out of any copy: each member's file in it reads as 2 TiB, however little
it takes on the disk.

A restore without the content works too, but loses some of it: amplop
fetches a message's text and attachments again from Gmail only when a
member opens them, search misses that text until then, and mail Gmail
has deleted since cannot be fetched at all. Files the restored database
does not name are deleted by the daily cleanup.

`docker compose down -v` deletes the volumes, including the only copy of
the database and the message content. Plain `docker compose down` keeps
them. Neither deletes [a content folder of your own](#message-content),
nor the `content` volume whose files you moved there: both hold members'
mail until you delete them.

### After a restore made another way

A restore by your database host, or a snapshot of the disk, brings back
sessions and messages that were still waiting to be sent, and amplop
cannot see that it happened. Stop Caddy and amplop before you restore, on
every machine, and tell amplop before it starts again. With your own
proxy, close its route to amplop first.

```sh
docker compose stop caddy amplop
# Restore the database here, and start PostgreSQL again if you stopped it.
docker compose run --rm --no-deps amplop record-restore
```

Then follow the steps above from `docker compose up -d --wait amplop`.
That start signs everyone out, ends every link sent before, and sends no
message that was waiting. It puts amplop under maintenance too, until you
end it as above. The line with `rebuild-search` rebuilds the search index
before Caddy opens the site.

If you forget it, amplop can send such a message a second time, and a
session someone ended, or a link someone used, works again. amplop is then
not under maintenance either, so someone deactivated since the backup can
sign in. Record it as soon as you notice, with amplop stopped: the messages
already sent stay sent, and amplop then takes the time it last ran for the
time of the backup.

## Message content

The text of messages, and attachments once someone opens them, are files
in the `content` volume. amplop does not encrypt them, so anyone who can
read the server's disk can read this mail: encrypt the disk that holds
Docker's volumes, or the folder of your own below, e.g. with LUKS when
installing the server.

The volume grows with members' mail, and a full disk stops the database
too, so watch the free space. This shows the space left on the disk that
holds Docker's volumes:

```sh
docker compose exec postgres df -h /var/lib/postgresql
```

Each file is compressed with gzip. To read one by hand, copy it out of
the container and unpack it with `gzip -dc < <file>`.

amplop keeps the files in `amplop-content`, a folder of its own that it
makes in the volume. Each time it starts, it closes that folder to other
users of the server, and writes and deletes an empty file in it. If that
fails, it stops with an error, which `docker compose logs amplop` shows,
and Docker's restart policy starts it again.

A disk that fills up or fails while amplop runs does not stop amplop
itself. But the volume shares its disk with the database, which then
stops, and the site with it. If the files are on a disk of their own, as
below, signing in and the mail list keep working:

- When that disk is full, members still open what is stored, but nothing
  new is saved: text that is not stored yet and attachments nobody opened
  before do not open, and new mail's text is not added to search.
- When that disk fails, so that nothing on it can be read or saved, no
  text or attachment opens, and new mail's text is not added to search.
  Each [rebuild of the search index](#the-search-index), which amplop also
  runs every night, then takes the text of older mail out of search too.
  The first rebuild after the disk is mended brings it all back.

A damaged text is fetched again from Gmail when a member opens its
message, a damaged attachment when a member downloads it. For each file
it cannot read, the log has a warning,
`stored message content can't be read`.

To keep the files elsewhere, e.g. on a larger disk, make a folder on it
that belongs to user and group 65532, which the image runs as, and that
no other user can write, by its mode or by an access list it inherits:

```sh
sudo install -d -o 65532 -g 65532 -m 700 /mnt/mail/amplop
```

Then mount it in place of the volume in `compose.override.yaml`, which
Compose reads by itself:

```yaml
services:
  amplop:
    volumes:
      - type: bind
        source: /mnt/mail/amplop
        target: /var/lib/amplop/content
        bind:
          create_host_path: false
```

- Use a folder inside the mounted disk, not the mount point itself. With
  `create_host_path: false`, Docker then refuses to start amplop while the
  disk is not mounted, where amplop would otherwise fill the server's own
  disk. Once it is mounted, run `docker compose up -d`.
- If amplop finds the folder empty while its database names content, it
  starts and logs a warning, `the content folder is empty`. After a
  restore without the content that is right. Otherwise stop amplop, and
  mount the disk or put the folder back.
- One folder belongs to one database: amplop deletes files its database
  does not name, so a second amplop on the same folder would lose its
  content.
- Leave amplop its own user: run as root, it cannot tell a folder another
  user put there from its own.
- An NFS export needs the `sync` option: with `async`, the file server
  says a file is saved before it is, and amplop cannot tell. Export it to
  amplop's machines alone, over a private network or with `xprtsec=tls`
  or `sec=krb5p`
  ([nfs(5)](https://man7.org/linux/man-pages/man5/nfs.5.html)): by
  default NFS encrypts nothing, so mail could be read on the way. While a
  network mount does not answer, whatever amplop reads or writes there
  waits, and cannot be cancelled. amplop is not tested on SMB shares and
  may refuse one at start.

To move the files of the `content` volume there, save the file above, then
run these commands in place of a plain `docker compose up -d`. A running
amplop would keep saving to the volume, so it stops first. The copy runs
in the PostgreSQL image, since amplop's has no shell, and keeps the
files' owner, which `docker compose cp` does not when it copies them from
a container into a folder of the server:

```sh
docker compose stop amplop &&
docker run --rm --user root --volumes-from "$(docker compose ps -aq amplop)" -v /mnt/mail/amplop:/new "$(docker compose config --images postgres)" cp -a /var/lib/amplop/content/amplop-content /new/ &&
docker compose up -d
```

If the copy prints an error, e.g. because the new disk is too small,
amplop stays stopped, as the new folder holds only part of the files. Do
not start it: mend the cause and run the same commands again, which copy
every file again.

amplop now deletes mail only in the new folder, so the old volume would
keep its copy for good. Once the commands have ended without an error and
amplop runs, delete the volume:

```sh
docker volume rm amplop_content
```

If amplop stops with `permission denied`, the folder belongs to another
user, e.g. after a restore that did not keep owners. This gives it back,
with the PostgreSQL image, since amplop's has no shell:

```sh
docker compose stop amplop
docker run --rm --user root --volumes-from "$(docker compose ps -aq amplop)" "$(docker compose config --images postgres)" chown -R 65532:65532 /var/lib/amplop/content
docker compose up -d
```

## Administrator recovery

`amplop recover-admin` restores an administrator who lost their
password, authenticator, and backup codes. Only a trusted host operator
should run it. Before recovering another administrator, verify who they
are through your own process. The command trusts whoever can write to
the database: it asks for no amplop session, old password, two-factor
code, or setup token. Members cannot be recovered this way.

An administrator who only forgot their password can use password reset
instead, once their email address is verified, but not while amplop is
under maintenance after a [restore](#backups). Setup does not verify
the first administrator's address, so one who forgets their password
before verifying it needs this command.

With amplop running:

```sh
docker compose exec amplop amplop recover-admin admin@example.com
```

It asks for the new password twice without echoing it, shows what it
will change, and asks to continue; only `y` or `yes` goes ahead. To
supply the password from a password manager instead, pipe one line in
and add `-T`, which skips the confirmation:
`docker compose exec -T amplop amplop recover-admin admin@example.com`.
The line is used as it is, spaces included. Never put the password in
arguments, environment variables, or shell history. Outside Compose, run
the same command in amplop's container with `docker exec -it`, or
`docker exec -i` for piped input.

The command replaces the password, removes two-factor authentication
and every backup code, starts a stopped two-factor offer again, ends
every session, unfinished sign-in, and password reset link, and clears
the account's failed attempts. It records an `admin-recovered` event in
the audit log and saves an email notice, which amplop sends to every
administrator who is active by then. With the option
`--remove-system-email` it also removes the system email settings, which
it records as `system-email-removed`, and every account's password reset
links, and refuses the account's current password. All of this commits
together, or none of it does. The administrator then signs in with the
new password, and amplop offers to turn on two-factor authentication
again.

If someone else may have been in the account, look at the mail server
and the username the command names, so run it without `-T`. If they are
not yours, answer `n` and follow
[When system email changes](#when-system-email-changes).

Recovery leaves a deactivation in place. amplop cannot deactivate an
administrator, but one deactivated directly in the database stays unable
to sign in: clear `users.deactivated_at` as well.

The command also says whether the administrators will be emailed. With
`--remove-system-email` nobody is. If system email is not set up, or has
not passed a test message, set it up and send a test before amplop
tries, or no email goes out. To see whether each one went out, look for
`recovery notice` in `docker compose logs amplop`. A line with
`msg="recovery notice"` has the recipient's `user_id` and the `outcome`;
one with `not sent` or `failed` in its `msg` has the error. A
`system email send failed` line beside it says where the send failed and
what the mail server answered.

If the command says success is unconfirmed, after an interrupt or a
database error, check the [audit log](#audit-log) for its
`admin-recovered` event before running it again.

## When system email changes

System email is the mail server amplop sends its own messages through, password reset links among them, so whoever controls it can read those links.
Saving its settings therefore asks for the administrator's amplop password.
When an administrator saves its settings over earlier ones, amplop emails every active administrator, through the settings that were replaced, so that the change cannot redirect the message.
The email says when the change was made and from which account, and names no setting.
amplop also shows every administrator a banner in the app, which says until when it stays.
A save does neither when no settings were in place.
Settings, System email says who saved the settings last.

First ask every administrator, in person or by phone, whether they made the change: someone in an account can also answer its email.
If nobody did, do this in order:

1. Run [`amplop recover-admin`](#administrator-recovery) for the account the email names (without an email, the one whose ID is the event's `actor_user_id`), with the option that also removes the system email settings:
   `docker compose exec amplop amplop recover-admin --remove-system-email admin@example.com`
   It asks for a new password and refuses the current one. Choose one you have never used: an old one may be known.
   It then replaces the password, removes two-factor authentication if the account has any, ends every session, and stops amplop's emails, all at once.
   Reset links sent before no longer work, for any account.
   It also prints the settings it removed, all but the password. Keep them: nothing else records them.
   Don't leave the option out: with the new settings still in place, whoever saved them could ask for a password reset link for this account and get back in.
   Don't use "Forgot password?" for this.
2. Sign in to that account at once, and set up two-factor authentication before anything else: until then the password alone opens the account.
   Settings, System email must open an empty form. If it shows a mail server, or amplop refuses the new password or asks for a code you did not set up, start again at step 1.
   In Settings, Registration, close registration, even if it should be open: that ends every registration link sent before.
   In Settings, Members, deactivate every member: that signs them out everywhere. Until step 3 lets them back in, their mail stops syncing, and messages still waiting to be sent fail.
   Enter the earlier settings: the mail server, its port and security, the username, the password, and the From address.
   amplop keeps no copy to go back to, so you need the mail account's password, or a new one from your mail provider.
   Then send a test message: step 3 needs password reset links, which go through this mail server.
3. Let the members who should have an account back in, one at a time, each while you speak to them, in person or by phone. An address you know does not prove that its owner uses the account.
   While amplop is under maintenance after a [restore](#backups), end that first: until then no member can reset a password or sign in.
   Reactivate the account, and have them choose a new password at once with "Forgot password?" on the sign-in page, and sign in with it. If no email comes, see [Limits](#limits).
   If the link or the new password does not work, deactivate the account and start again with this member.
   If amplop asks for a code they can't give, deactivate it and leave it so: amplop can't remove two-factor authentication from a member's account yet.
   Then have them disconnect, in Connected accounts, each mail account that is not theirs. Do the same in yours.
   If registration should be open, open it again.

amplop tries again for a while when the replaced mail server can't be reached, and stops at once when that server refuses the sign-in, or refuses the message for good.
So no email comes when the replaced settings no longer work.
A missing email is no proof that nothing changed: the [audit log](#audit-log) lists every save as `system-email-saved`.
To see what became of one, look for `system email change notice` in `docker compose logs amplop`.
A line with `msg="system email change notice"` has the recipient's `user_id` and the `outcome`; one with `not sent` or `failed` in its `msg` has the error.
A `system email send failed` line beside it says where the send failed and what the mail server answered.

## Limits

amplop refuses a request, answers it but sends no email, or signs out the
browser used longest ago, once there were too many of its kind. The
limits keep passwords and codes from being guessed, other people's
inboxes and your mail account from being flooded, and one script from
slowing amplop for everyone.

A *client* in this table is one IPv4 address, or one IPv6 network, which
is what a home usually gets. People behind one address, e.g. in one
office, are one client.

| Limit | At most | What the person sees | In the log | `clear-limits` |
|---|---|---|---|---|
| Wrong passwords and setup tokens | 5 in 15 minutes for one email address from one client, 50 in 15 minutes from one client | Too many failed attempts. | `problem=sign-in-throttled` | clears it |
| Wrong authenticator and backup codes | 5 in 15 minutes, 20 in 24 hours for one member | Too many failed code attempts. | `problem=totp-throttled` | clears it |
| Registration emails, to everyone together | 50 in 1 hour | Too many registration requests were made recently. | `problem=registration-throttled` | clears it |
| Registration emails, to one address | 3 in 1 hour, 5 in 24 hours | "Check your email", as always, but no email comes | `outcome="skipped: the address is over its limits"` | clears it |
| Password reset requests | 10 in 15 minutes from one client | Too many password reset requests were made recently. | `problem=password-reset-throttled` | clears it |
| Password reset links, to one member | 3 in 1 hour, 5 in 24 hours | "Check your email", as always, but no email comes | `outcome="skipped: the account is over its limits"` | clears it |
| Email verification links | 3 in 15 minutes, 10 in 24 hours to one member | Too many verification links were sent recently. | `problem=email-verification-throttled` | clears it |
| Messages sent | 30 in 15 minutes, 200 in 24 hours by one member | Too many messages were sent recently. | `problem=send-throttled` | clears it |
| Gmail connections left unfinished | 5 in 10 minutes by one member | Too many Gmail connections were started recently. | `problem=connect-throttled` | leaves it |
| Syncing by hand | 1 in 15 seconds for one connected account | in Connected accounts, that the account was checked moments ago; in the inbox nothing, as a check is running | `problem=sync-throttled` | leaves it |
| Searches running at once | 2 at once by one member | usually nothing: the web app tries again by itself | `problem=searches-running` | leaves it |
| Bursts of requests without a session | 20 at once, then 1 a second, from one client for each action, e.g. signing in | Too many requests in a short time. | `problem=too-many-requests` | leaves it |
| Signed-in browsers | 100 for one member | nothing: signing in still works, and the browser used longest ago is signed out | `msg="session cap reached"` | leaves it |

The limits on searches and on bursts count in each copy of amplop by
itself. The address of each signed-in browser is in the member's settings,
under Signed-in browsers.

To each sentence that starts with "Too many", the web app adds when to try
again. In the log, each refusal is the request's own line, with how long to
wait, the client, and the member's ID if someone was signed in:

```
level=WARN msg=request method=POST path=/api/v0/sessions status=429 duration=2.1ms problem=sign-in-throttled wait=14m20s client=203.0.113.7/32 request_id=0b0e0c52-7f0e-4a0f-9d0c-2f6f0f6c9a11
```

To find every refusal:

```sh
docker compose logs amplop | grep status=429
```

**Someone says no email came?** Each of these lines but `outbound
connection refused`, explained below, has its `outcome`, which says
whether amplop sent it or why not, or, for a send that failed, its error:

```sh
docker compose logs amplop | grep -E 'registration email|password reset link|system email change notice|system email send failed|outbound connection refused'
```

A line `outbound connection refused` with `rule=floor` means amplop would
not connect: the mail server's name leads to the address in `addr`, which
amplop never uses for mail, such as a cloud provider's metadata service or
any other link-local address (`169.254.x.x`). Check the host in the system
email settings, and what its name resolves to.

**Everyone is refused at once?** Check the proxy setting first. When the
lines of different people show the same `client`, amplop sees your proxy
in place of each visitor, so they all share one count.
`AMPLOP_TRUSTED_PROXIES` must name the proxy: see [Using your own proxy
instead of Caddy](#using-your-own-proxy-instead-of-caddy). If only
registration refuses, its limit for everyone together is full.

To let people try again without waiting, clear the counts:

```sh
docker compose exec amplop amplop clear-limits
```

It prints how many attempts each limit had counted. A 0 means that limit
was refusing nobody. Any other number adds up everyone's attempts, so a
high one does not mean that someone was refused; the log says who was.

It clears the counts for everyone, someone who is guessing passwords
included, so read the log first. It ends nothing else: links in emails
keep working, and members stay signed in. The limits it leaves clear
themselves within minutes, except the one on signed-in browsers, which is
always there. The [audit log](#audit-log) records that it ran, as
`limits-cleared`. If someone is still refused, run it again. With amplop
stopped, run `docker compose run --rm amplop clear-limits`.

**Guessing one member's password.** amplop does not lock an account after
wrong passwords: a stranger could then keep a member out of their mail by
typing wrong ones. So someone with many addresses gets the table's tries
from each of them. Long passwords and two-factor authentication stand
against that. Turn two-factor authentication on, and ask your members to
turn it on too. When many clients give wrong passwords for one
account in a short time, the log says so, about once a day for each
account, and nobody is refused. Each copy of amplop warns by itself, and a
restart forgets.

```
level=WARN msg="wrong passwords for one account from many clients" user_id=7 clients=14 request_id=5f0c1f0e-3b7a-4c52-8a39-7d2f4e1b9c60
```

Ask that member to turn on two-factor authentication. This shows who it is:

```sh
docker compose exec -T postgres psql -U amplop amplop -c 'SELECT email FROM users WHERE id = 7;'
```

## Audit log

amplop records some changes to accounts and instance settings, each run of
[`clear-limits`](#limits), each [restore](#backups) it prepared the
database after (`database-restored`), and the end of the maintenance that
follows one (`maintenance-ended`), in the `audit_events` table, e.g. a
member's deactivation or a save of the system email settings. Not every
change is recorded. An event says what happened and who was involved,
never the values saved or any credential. For a `system-email-saved` nobody
you trust made, see [When system email changes](#when-system-email-changes).

| Column | Meaning |
|---|---|
| `id` | The event's number, increasing with each event |
| `occurred_at` | When it happened |
| `action` | What happened, e.g. `system-email-saved` |
| `actor_user_id` | The member who did it; empty for the host operator, e.g. `recover-admin`, `clear-limits`, or `end-maintenance`, for amplop itself, e.g. `database-restored`, or someone without a session, e.g. a person following an emailed link |
| `target_user_id` | The account it was done to; empty for a change to the whole instance, e.g. a setting, `clear-limits`, `database-restored`, or `maintenance-ended` |

To list the newest events:

```sh
docker compose exec -T postgres psql -U amplop amplop -c 'SELECT id, occurred_at, action, actor_user_id, target_user_id FROM audit_events ORDER BY id DESC LIMIT 50;'
```

## Using your own proxy instead of Caddy

If the server already runs nginx or another proxy, turn Caddy off and
publish amplop on loopback for that proxy. Create `compose.override.yaml`
next to `compose.yaml`; Compose and `upgrade.sh` read it automatically:

```yaml
services:
  caddy:
    # Starts only with --profile caddy, so up and upgrade.sh skip it.
    profiles: ["caddy"]
  amplop:
    ports:
      - 127.0.0.1:8080:8080
    environment:
      # A proxy on this host reaches the published port through the edge
      # network's gateway, so that address sends the client's address.
      AMPLOP_TRUSTED_PROXIES: 10.83.70.8/32
```

If Caddy already ran, remove it with `docker compose rm -sf caddy`, then
run `docker compose up -d`. Only programs on the server can reach
`127.0.0.1:8080`, and every one of them arrives from that gateway, so
any of them could claim a client address. This setup assumes no
untrusted users on the server, as a host proxy does anyway.

amplop answers on `127.0.0.1:8080` as soon as it starts, so stopping
Caddy does not close the site. During a [restore](#backups), close your
proxy's route to amplop.

If your proxy serves amplop on a name other than `AMPLOP_DOMAIN`, or on a
port other than 443, set `AMPLOP_PUBLIC_URL` in `.env` to that address.
Links in amplop's emails start with it.

Your proxy must serve HTTPS, since amplop's cookies are HTTPS-only, and:

- keep the browser's `Host` header, which amplop compares with `Origin`;
- set `X-Forwarded-For` to the client's address, replacing any value the
  client sent;
- pass `Origin` and `Sec-Fetch-Site` through unchanged;
- pass amplop's error responses through unchanged, body included: the web
  app reads them, e.g. to tell that a session ended;
- pass `/api/v0/ready` on as every other address: a page that was told that
  amplop is updating asks it, and says so until amplop answers there, or
  until the page is loaded again;
- send `Strict-Transport-Security` if you want HSTS, as Caddy does here.

[Reverse proxies](../backend/README.md#reverse-proxies) has an nginx
server block that does this; point its `proxy_pass` at
`http://127.0.0.1:8080`.

Some proxies, e.g. Traefik, find containers through Docker and send
nothing to one that is not `healthy`. Members then get the proxy's own
error while amplop updates its database, in place of amplop's answer that
it is updating. To show them that, let the health check ask only whether
amplop runs, in `compose.override.yaml`:

```yaml
services:
  amplop:
    healthcheck:
      test: ["CMD", "/usr/local/bin/amplop", "check-health"]
```

`healthy` then no longer says that amplop serves, and neither does the
end of `docker compose up -d --wait`: ask
[`/api/v0/ready`](#when-amplop-is-not-ready). `upgrade.sh` then goes on as
soon as the new release answers, so it no longer starts the previous image
when the new one answers but never serves. Leave this out with several
copies, where the proxy must send nothing to a copy that is not ready.

## Good to know

### Letting others create accounts

Registration starts closed, so the first administrator is the only
account. To let others join, the administrator opens Settings, saves the
system email settings, sends a test message that passes, and opens
registration there. Turn on two-factor authentication before that: from
then on, [your password opens more than your own
mail](#an-administrator-without-two-factor-authentication). Visitors
then find "Create an account" on the sign-in page and get their sign-up
link by email. While amplop is under maintenance after a
[restore](#backups), nobody can join, also when registration is open.

Anyone who can reach your domain can join, and each member adds storage
and sync work to the server. If only some people should join, close
registration again once they have, or keep amplop behind a VPN. amplop
[limits](#limits) the registration emails it sends each hour, links and
notices for all visitors together, so strangers cannot make it send
unlimited mail through your mail account.

### An administrator without two-factor authentication

Two-factor authentication asks for a code from an authenticator app after
the password. amplop offers it after each sign-in until the account turns
it on or says "Don't ask again", and it stays a choice, for an
administrator too. Turning it off, a password reset, and
[`amplop recover-admin`](#administrator-recovery) start the offer again.

Without it, whoever knows an administrator's password can do everything
the administrator can. That is more than reading one person's mail: they
could save a mail server of their own as system email, ask for a password
reset for each member with a verified email address, and receive the links.
They could then read the mail of every member who has no two-factor
authentication, since a password reset does not turn it off. If you are the
only member, your own mail is what is at stake.

So turn it on, under Settings, Security, before others join, and ask them
to turn it on too: it protects their mail also when your password is known.

### Firewalls

Only Caddy publishes ports. Docker's port publishing bypasses host
firewalls such as ufw, so a port you publish yourself is reachable even
if the firewall says otherwise. Bind it to `127.0.0.1`, as above, unless
it must be public.

### IPv6

The edge network has IPv6, so Caddy sees each visitor's real address.
That needs Docker's `ip6tables` setting, which is on by default.

### Address conflicts

The networks use fixed subnets, `10.83.70.0/28` and
`fd24:44bd:915f::/64`, so amplop trusts exactly Caddy's addresses. If
Docker reports that a pool overlaps, change them in `compose.yaml` as its
comment says. For the same reason only one such stack fits on a host.

### Using your own PostgreSQL

This stack runs its own PostgreSQL. To run amplop on one you already have,
version 18, read what its database needs in
[Migrations](../backend/README.md#migrations); the backup, restore, and
upgrade steps here are for this stack's.

### Changing the Caddyfile

Edit `caddy/Caddyfile`, then reload Caddy without a restart:

```sh
docker compose exec -w /etc/caddy caddy caddy reload
```

### Rotating keys and the database password

`example.env` gives the steps; [Encryption keys](../backend/README.md#encryption-keys)
explains rotation and what a lost key breaks.

### A trial on localhost

Use a machine with no other amplop stack: the fixed subnets allow one per
host, and every stack of this file alone builds the same `amplop:local`
image. Copy `example.env` to `.env.trial`, which git ignores, fill it
in with `AMPLOP_DOMAIN=localhost`, and set `AMPLOP_CADDY_HTTP_PORT` and
`AMPLOP_CADDY_HTTPS_PORT` if 80 and 443 are taken. With another HTTPS
port, set `AMPLOP_PUBLIC_URL` to match, e.g. `https://localhost:8443`,
or links in amplop's emails point at port 443. Add
`COMPOSE_PROJECT_NAME=amplop-trial` to it, so every command with this
file works on the trial's own containers and volumes:

```sh
docker compose --env-file .env.trial up -d --build --wait
docker compose --env-file .env.trial down -v
```

If the first command fails, or does not return, see [When amplop is not
ready](#when-amplop-is-not-ready), with `--env-file .env.trial` in its
commands too.

Caddy then uses a certificate from its own local CA, which browsers warn
about. To try Gmail there, create a client for the trial as
[Connecting Gmail](#connecting-gmail) says, with the trial's
`AMPLOP_PUBLIC_URL` in its redirect URI, rather than reusing your server's;
[What Google limits](#what-google-limits) says why.

### Build caches

Builds keep downloaded Go modules, compiled packages, and web packages in
Docker's build cache, so upgrades rebuild in seconds. `docker build
--no-cache` builds without them but keeps them. To delete amplop's
caches:

```sh
docker buildx prune --filter type=exec.cachemount --filter 'description~=amplop-(gomod|gobuild|pnpm)'
```
