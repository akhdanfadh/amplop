# Security policy

## Reporting a vulnerability

Please report a vulnerability privately through GitHub: open the
repository's Security tab and choose Report a vulnerability. Do not open
a public issue, discussion, or pull request for it.

Include what you can of:

- what an attacker can do, and what they need first, e.g. an account or
  a position on the network;
- the steps or a request that shows it;
- the version or commit you tested, and anything about your setup that
  matters, e.g. your own proxy instead of Caddy.

I maintain amplop on my own and answer on a best-effort basis. Give a fix
time to reach installations before you publish details.

## Supported versions

amplop has no release yet.
Fixes land on the default branch.
Until the first release an installation cannot be upgraded: to get a fix, [build amplop again](backend/README.md#run-this-checkouts-image) and start with an empty database.
