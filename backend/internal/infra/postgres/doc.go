// Package postgres is amplop's database kit: it opens the connection pool, on
// a database this release may run on or, for a command that works before an
// update, may update, applies the migrations, records a restore and prepares
// the database after it, records audit events, holds a session's advisory
// locks, and holds the order in which every transaction takes its locks.
//
// DESIGN: Every transaction that writes runs at READ COMMITTED and closes
// each gap between a read and the write that depends on it with a lock.
// Eleven reads stay open, because every order gives a result the two requests
// give one after the other: the kept session when a member ends the others
// (identitystore's DeleteUserOtherSessions), the session that stops the
// two-factor offer (identitystore's StopTOTPOffer), the session that saves
// system email (identitystore's UpdateSystemEmail), the session that sends a
// test message (identitystore's ReserveTestMessage), whether amplop is under
// maintenance at a sign-in (identitystore's StartSignIn), the system email
// settings and the members that an end of maintenance depends on (both
// identitystore's UpdateMaintenance), the system email settings, the state of
// maintenance, and the accounts that sending the emails about a restore depends
// on (all identitystore's EnqueueRestoreEmails), and the sessions a sign-in ends
// at the cap (identitystore's DeleteUserSurplusSessions), where one that is used
// meanwhile ends as if the sign-in had come first. The six
// read-only transactions that fill a page (the conversation list, its
// count of newer ones, the place counts, one conversation, the labels, and
// the found messages) run at REPEATABLE READ, so a page's reads share one
// snapshot. Locks are taken in the order below, so that no two
// transactions each wait for a lock the other holds, but for the pairs
// named after the list. A transaction may skip ranks and never goes back
// up:
//
//  1. An advisory lock, for a count over rows that may not exist yet: a
//     client's sign-in attempts, a client's password-reset requests, every
//     registration request or a save of the registration state, every test
//     message of system email or the removal of its settings
//     (attemptstore.LockClient, attemptstore.LockLimit), the next colour
//     among a member's accounts.
//  2. The registration row, the maintenance row, or the system_email row or
//     its table lock, under which a save also adds a system_email_replacements
//     row. A job deletes that row alone, with no other lock. A recovery that
//     removes the settings takes the table lock before the member's row. No
//     transaction takes two of the registration row, the maintenance row, and
//     system email's locks.
//  3. The table lock on users, for the first administrator. Every write
//     to users takes a table lock that conflicts with it, so a transaction
//     that has written users takes no other users row after that write.
//  4. The member's users row. A second users row, the acting
//     administrator's, is only ever reached by the foreign key of the
//     audit events that identitystore's UpdateMember and UpdateMaintenance
//     record, before they write users. UpdateMaintenance then writes every
//     member's row in one statement, under the maintenance row. It changes no
//     key column, so it waits for no audit event's foreign key. Another
//     transaction that holds a member's row waits at most for the
//     administrator's, which this one only shares.
//  5. The member's sessions rows and the rows a member owns (challenges,
//     two-factor rows, links), in any order, under the member's row. A
//     delete of sessions goes after the others: it takes connect states,
//     rank 8. A sign-in also deletes the session its request carried, which
//     may be another member's and is then taken without its owner's row, in
//     the statement that deletes the member's own sessions. A session alone
//     may be locked first, by a request that locks nothing else. The
//     registration links sit here too, after the lock on registration's
//     attempts. A recovery that removes the system email settings locks the
//     password reset links' table here, under the recovered member's row, and
//     deletes every account's links without their owners' rows. The attempts
//     sit here too: a limit's are deleted under the lock its count takes, a
//     member's failed sign-ins also by email under the member's row, and a
//     single one by its ID with no other lock, or, when the commit that saved
//     it got no answer, under the lock it was counted under. Saving one waits
//     for no one, so it needs no rank. A member's restore_notices row sits here
//     as well: a dismissal, and the job that sends the email about a restore,
//     lock it with no other lock. The end of a restore's maintenance, and an
//     administrator who sends those emails, lock many members' in one
//     statement, by user ID. The end holds their owners' rows only when it
//     expires members' passwords, and then the members' alone; the
//     administrator who sends holds none.
//  6. The connected_accounts row.
//  7. The account's sync_states row, or its outgoing_messages rows. No
//     transaction takes both, except a disconnect, whose cascade deletes
//     both after the account.
//  8. The mail rows under them; a connect state, which goes with its
//     session or its account; and a member's idempotency keys, written
//     under the member's lock.
//  9. The job library's rows, after every amplop lock.
//
// DESIGN: A cleanup's batch over amplop's own tables, which takes rows of
// ranks 5 and 8, and amplop clear-limits, which takes attempts, stand
// outside this order: each takes no earlier lock and skips the rows another
// transaction holds, so it waits for none of them, except the connect
// states that go with a session a cleanup deletes, and the password reset
// links' cleanup, which waits, holding nothing, for the table lock of a
// recovery that removes the system email settings.
//
// DESIGN: The row of oldest_program stands outside this order: only
// [Migrate] writes it, under the migration lock, in a transaction that takes
// no other lock.
//
// DESIGN: The transaction that prepares a restored database stands outside
// this order: it empties the schema transient, ranks 5 and 8, table by table,
// writes the row of database_generation, which nothing else writes, then
// changes each area's rows, those of users, rank 4, the maintenance row,
// rank 2, those of restore_notices, rank 5, and those of outgoing_messages,
// rank 7, and may save jobs, rank 9.
// [Migrate] runs it under the migration lock, and refuses beside a copy that
// holds the copy lock ([HoldCopyLock]), and [Open] refuses the database until
// it has committed. What holds no copy lock can still wait for it, deadlock
// with it, or save a row it does not see, e.g. a session, which then
// stays: a copy that just lost the lock and has not stopped yet, or a command
// that was open through the restore, e.g. amplop recover-admin. PostgreSQL ends
// one side of a deadlock: a request answers 500, a command fails, or the update
// fails, the record stays, and the next update prepares the database.
// [RecordRestore] writes the record in one statement that takes no other lock.
// One that meets this transaction waits for it, then records anew, and the next
// update prepares the database once more.
//
// DESIGN: A statement that deletes several sessions can still deadlock with
// a disconnect. Each takes connect states with it, in an order of its own, so
// when two of the sessions hold a state for the account, each can wait for the
// other's. PostgreSQL then ends one of the two, which saves nothing: a request
// answers 500, and a cleanup deletes the rows at its next run (#178 tracks
// closing it).
//
// DESIGN: Two sign-ins can still deadlock with each other, each in a browser
// signed in to the other's account, when each of those two sessions is also
// expired or beyond its owner's cap, so that each sign-in deletes both.
// PostgreSQL promises no order for the rows of one statement. Nothing depends
// on it: one of the two would answer 500 and save nothing, and the next try
// works.
//
// DESIGN: Mail's colour lock is an advisory lock of rank 1, so connecting
// an account takes it before the member's row, which the account's
// foreign key takes.
//
// DESIGN: A session's advisory locks stand outside this order: [HoldLock]
// takes one for one session alone, e.g. on a worker's name, and [HoldCopyLock]
// the copy lock, which every running copy shares. No transaction holds them,
// and each is taken with pg_try_advisory_lock or its shared form, which never
// wait, so they join no deadlock. They share rank 1's key space, the 64-bit
// hash of a text; every amplop lock's text starts with amplop. and its purpose,
// e.g. amplop.attempts:, amplop.worker-name:, or amplop.copy, so two purposes
// never lock the same text.
//
// DESIGN: The migration lock, which [Migrate] takes, stands outside this
// order: a session holds it, no transaction, and it is taken with
// pg_try_advisory_lock, which never waits. Its key is a number of its own, not
// the hash of an amplop text.
//
// DESIGN: SERIALIZABLE was tried and not taken. A sync write and a
// member's action both write an account's one sync_states row, and under
// a stress load most of those transactions failed and had to run again,
// where READ COMMITTED only waits. PostgreSQL also checks only
// SERIALIZABLE transactions against each other, so one statement left at
// another level breaks a rule without any error.
package postgres
