// Package postgres is amplop's database kit: it opens the connection pool,
// applies the migrations, records audit events, holds a session's advisory
// lock, and holds the order in which every transaction takes its locks.
//
// DESIGN: Every transaction that writes runs at READ COMMITTED and closes
// each gap between a read and the write that depends on it with a lock.
// The six read-only ones that fill a page (the conversation list, its
// count of newer ones, the place counts, one conversation, the labels,
// and the found messages) run at REPEATABLE READ, so a page's reads share
// one snapshot. Locks are taken in the order below, so that no two
// transactions each wait for a lock the other holds. A transaction may
// skip ranks and never goes back up:
//
//  1. An advisory lock, for a count over rows that may not exist yet: a
//     client's sign-in attempts, a client's password-reset requests, a
//     registration request, the next colour among a member's accounts.
//  2. The registration row, then the system_email row or its table lock.
//  3. The table lock on users, for the first administrator and for
//     completing a registration. Every write to users takes a table lock
//     that conflicts with it, so a transaction that has written users
//     takes no other users row after that write.
//  4. The member's users row. A second users row, the acting
//     administrator's, is only ever taken as a key-share lock, by the
//     foreign key of an audit event.
//  5. The member's sessions rows and the rows a member owns (challenges,
//     two-factor rows, links, two-factor and password-reset attempts), in
//     any order, under the member's row. A session alone may be locked
//     first, by a request that locks nothing else. The registration links
//     and attempts sit here too, after the registration-attempt lock or
//     the table lock on users. Sign-in attempts are the exception: a
//     sign-in deletes every client's old attempts under its own client's
//     advisory lock, so two such deletes, or one and a delete of a
//     member's attempts by email (identitystore's endSignIns, or password
//     reset's own), lock the same rows in each statement's own order. That
//     is a deadlock in theory only.
//  6. The connected_accounts row.
//  7. The account's sync_states row, or its outgoing_messages rows. No
//     transaction takes both, except a disconnect, whose cascade deletes
//     both after the account.
//  8. The mail rows under them; a connect state, which goes with its
//     session or its account; and a member's send attempts and
//     idempotency keys, written under the member's lock.
//  9. The job library's rows, after every amplop lock, except a send's
//     idempotency key, which is inserted after its job under the member's
//     lock.
//
// DESIGN: Mail's colour lock is an advisory lock of rank 1, so connecting
// an account takes it before the member's row, which the account's
// foreign key takes. Two transactions leave the order on purpose:
// identitystore's UpdateRegistration takes the registration-attempt lock
// last, after the registration and system_email rows and the
// administrator's row, which is safe because a registration request takes
// none of those. mailstore's InsertOutgoingMessageCopy links the original
// message to its copy last, after the copy's job, which is safe because no
// transaction holding a message row waits for a job row. One does not fit
// yet: identitystore's UpdateMember writes the member's users row and only
// then takes the acting administrator's, through its audit event.
//
// DESIGN: A session's advisory lock, which [HoldLock] takes, stands outside
// this order: no transaction holds it, and it is taken with
// pg_try_advisory_lock, which never waits, so it joins no deadlock. It
// shares rank 1's key space, the 64-bit hash of a text; every amplop lock's
// text starts with amplop. and its purpose, e.g. amplop.sign-in: or
// amplop.worker-name:, so two purposes never lock the same text.
//
// DESIGN: SERIALIZABLE was tried and not taken. A sync write and a
// member's action both write an account's one sync_states row, and under
// a stress load most of those transactions failed and had to run again,
// where READ COMMITTED only waits. PostgreSQL also checks only
// SERIALIZABLE transactions against each other, so one statement left at
// another level breaks a rule without any error.
package postgres
