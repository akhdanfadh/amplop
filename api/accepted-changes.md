# Accepted API changes

`make lint` compares the contract with the last release's and fails on
each change that may break a client, unless a line here names it. Until
the API is `/api/v1`, it promises no compatibility, and a break meant
to be made goes here with its reason, so that each one is a choice
written down. From `/api/v1` on, the API's compatibility rules
([#2](https://github.com/akhdanfadh/amplop/issues/2)) decide what may.

To add one, paste the line the check printed for the change, whole, and
write the reason after it. Delete the entries once a release contains
them.

## Entries
