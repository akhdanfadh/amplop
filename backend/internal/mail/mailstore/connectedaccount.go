package mailstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore/sqlc"
	"amplop/internal/mail/provider"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// InsertConnectedAccount saves account with the credential seal returns for
// its ID, with its sync state, waiting, and the job of its first full sync,
// in one transaction, and returns the saved account. It returns
// [connectedaccount.ErrAlreadyConnected] when account.UserID already has
// account.Subject from account.Provider; the ID taken is then never used.
func (db *DB) InsertConnectedAccount(ctx context.Context, account connectedaccount.NewAccount, seal func(int64) encryption.Sealed) (connectedaccount.Account, error) {
	var saved connectedaccount.Account
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Take the ID first: the sealed token is bound to it.
		id, err := queries.NextConnectedAccountID(ctx)
		if err != nil {
			return fmt.Errorf("take connected account id: %w", err)
		}

		// 2. Seal the token for that ID.
		credential := seal(id)

		// 3. Wait for another connect of the user to end. The insert's
		// colour then counts that connect's account, which a statement
		// started before its commit would not see.
		if err := queries.LockAccountColors(ctx, account.UserID.Int64()); err != nil {
			return fmt.Errorf("lock account colours: %w", err)
		}

		// 4. Insert, unless the user already has the provider's subject.
		row, err := queries.InsertConnectedAccount(ctx, sqlc.InsertConnectedAccountParams{
			ID:                     id,
			UserID:                 account.UserID.Int64(),
			Provider:               string(account.Provider),
			Email:                  account.Email,
			OauthSubject:           account.Subject,
			RefreshTokenKeyID:      credential.KeyID(),
			RefreshTokenCiphertext: credential.Reveal(),
			CreatedAt:              account.CreatedAt,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return connectedaccount.ErrAlreadyConnected
		}
		if err != nil {
			return fmt.Errorf("insert connected account: %w", err)
		}

		// 5. Save the sync state and its first sync, a full one, in this
		// transaction, so no account is connected without them.
		if err := queries.InsertSyncState(ctx, id); err != nil {
			return fmt.Errorf("insert sync state: %w", err)
		}
		if _, err := db.jobs.EnqueueSync(ctx, tx, id); err != nil {
			return fmt.Errorf("save sync: %w", err)
		}
		saved = connectedAccountFromRow(sqlc.InsertConnectedAccountRow(row))
		return nil
	})
	if err != nil {
		return connectedaccount.Account{}, err
	}
	return saved, nil
}

// UpdateConnectedAccount saves, for userID's account accountID, the email and
// credential update returns, clears its need to reconnect, and returns it,
// in one transaction. It returns [connectedaccount.ErrNotFound] when userID has
// no such account.
func (db *DB) UpdateConnectedAccount(ctx context.Context, userID memberid.ID, accountID int64, update func(connectedaccount.Account) (connectedaccount.Reconnection, error)) (connectedaccount.Account, error) {
	var saved connectedaccount.Account
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the account, so two reconnects of it save one after the
		// other.
		row, err := queries.LockConnectedAccount(ctx, sqlc.LockConnectedAccountParams{ID: accountID, UserID: userID.Int64()})
		if errors.Is(err, pgx.ErrNoRows) {
			return connectedaccount.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock connected account: %w", err)
		}

		// 2. Let update decide.
		next, err := update(connectedAccountFromRow(sqlc.InsertConnectedAccountRow(row)))
		if err != nil {
			return err
		}

		// 3. Save the email and token update returns.
		updated, err := queries.UpdateConnectedAccount(ctx, sqlc.UpdateConnectedAccountParams{
			ID:                     accountID,
			UserID:                 userID.Int64(),
			Email:                  next.Email,
			RefreshTokenKeyID:      next.Credential.KeyID(),
			RefreshTokenCiphertext: next.Credential.Reveal(),
		})
		if err != nil {
			return fmt.Errorf("update connected account: %w", err)
		}
		saved = connectedAccountFromRow(sqlc.InsertConnectedAccountRow(updated))
		return nil
	})
	if err != nil {
		return connectedaccount.Account{}, err
	}
	return saved, nil
}

// ListConnectedAccounts returns userID's accounts, oldest first.
func (db *DB) ListConnectedAccounts(ctx context.Context, userID memberid.ID) ([]connectedaccount.StoredAccount, error) {
	rows, err := sqlc.New(db.pool).ListConnectedAccounts(ctx, userID.Int64())
	if err != nil {
		return nil, fmt.Errorf("list connected accounts: %w", err)
	}
	accounts := make([]connectedaccount.StoredAccount, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, storedAccountFromRow(row))
	}
	return accounts, nil
}

// DeleteConnectedAccount deletes userID's account accountID, moves its
// credential to an account removal with the job that revokes it if
// keepCredential returns true for the account, and saves the jobs that
// delete the account's stored content and that remove its messages from the
// search index, in one transaction. It returns the deleted account, or
// [connectedaccount.ErrNotFound] when userID has no such account.
func (db *DB) DeleteConnectedAccount(ctx context.Context, userID memberid.ID, accountID int64, keepCredential func(connectedaccount.StoredAccount) bool) (connectedaccount.StoredAccount, error) {
	var deleted connectedaccount.StoredAccount
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Delete the account, which deletes its connect states with it.
		row, err := queries.DeleteConnectedAccount(ctx, sqlc.DeleteConnectedAccountParams{ID: accountID, UserID: userID.Int64()})
		if errors.Is(err, pgx.ErrNoRows) {
			return connectedaccount.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("delete connected account: %w", err)
		}
		deleted = storedAccountFromRow(sqlc.ListConnectedAccountsRow(row))

		// 2. Save the jobs in this transaction, so they commit or roll back
		// with the disconnect: one revokes the token at Google, one deletes
		// the account's content from the store, and one removes its
		// messages from the search index, so none waits on another's
		// service.
		if keepCredential(deleted) {
			// The removal keeps the token, so the job needs only its ID.
			removalID, err := queries.InsertAccountRemoval(ctx, sqlc.InsertAccountRemovalParams{
				UserID:                 row.UserID,
				AccountID:              row.ID,
				Provider:               row.Provider,
				OauthSubject:           row.OauthSubject,
				RefreshTokenKeyID:      row.RefreshTokenKeyID,
				RefreshTokenCiphertext: row.RefreshTokenCiphertext,
			})
			if err != nil {
				return fmt.Errorf("insert account removal: %w", err)
			}
			if err := db.jobs.EnqueueAccountRemoval(ctx, tx, removalID); err != nil {
				return fmt.Errorf("save account removal: %w", err)
			}
		}
		if err := db.jobs.EnqueueAccountContentDeletion(ctx, tx, row.ID); err != nil {
			return fmt.Errorf("save account content deletion: %w", err)
		}
		if err := db.jobs.EnqueueSearchAccountRemoval(ctx, tx, memberid.From(row.UserID), row.ID); err != nil {
			return fmt.Errorf("save search account removal: %w", err)
		}
		return nil
	})
	if err != nil {
		return connectedaccount.StoredAccount{}, err
	}
	return deleted, nil
}

// RenameConnectedAccount sets the name of userID's account accountID,
// clearing it when empty, and returns the account with its credential. It
// returns [connectedaccount.ErrNotFound] when userID has no such account.
func (db *DB) RenameConnectedAccount(ctx context.Context, userID memberid.ID, accountID int64, name string) (connectedaccount.StoredAccount, error) {
	row, err := sqlc.New(db.pool).RenameConnectedAccount(ctx, sqlc.RenameConnectedAccountParams{Name: name, ID: accountID, UserID: userID.Int64()})
	if errors.Is(err, pgx.ErrNoRows) {
		return connectedaccount.StoredAccount{}, connectedaccount.ErrNotFound
	}
	if err != nil {
		return connectedaccount.StoredAccount{}, fmt.Errorf("rename connected account: %w", err)
	}
	return storedAccountFromRow(sqlc.ListConnectedAccountsRow(row)), nil
}

// ReadAccountRemoval returns removal removalID, with whether a
// connected account is the same Google account, or
// [connectedaccount.ErrNotFound] when there is none.
func (db *DB) ReadAccountRemoval(ctx context.Context, removalID int64) (connectedaccount.Removal, error) {
	row, err := sqlc.New(db.pool).ReadAccountRemoval(ctx, removalID)
	if errors.Is(err, pgx.ErrNoRows) {
		return connectedaccount.Removal{}, connectedaccount.ErrNotFound
	}
	if err != nil {
		return connectedaccount.Removal{}, fmt.Errorf("read account removal: %w", err)
	}
	return connectedaccount.Removal{
		UserID:     memberid.From(row.UserID),
		AccountID:  row.AccountID,
		Credential: encryption.SealedFrom(row.RefreshTokenKeyID, row.RefreshTokenCiphertext),
		Shared:     row.Shared,
	}, nil
}

// DeleteAccountRemoval deletes removal removalID; one already gone
// is no error.
func (db *DB) DeleteAccountRemoval(ctx context.Context, removalID int64) error {
	if err := sqlc.New(db.pool).DeleteAccountRemoval(ctx, removalID); err != nil {
		return fmt.Errorf("delete account removal: %w", err)
	}
	return nil
}

// ReadConnectedAccountAccess returns account accountID's credential and whether its
// provider work has stopped. It returns [connectedaccount.ErrNotFound] when
// there is no such account.
func (db *DB) ReadConnectedAccountAccess(ctx context.Context, accountID int64) (connectedaccount.AccessState, error) {
	row, err := sqlc.New(db.pool).ReadConnectedAccountAccess(ctx, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return connectedaccount.AccessState{}, connectedaccount.ErrNotFound
	}
	if err != nil {
		return connectedaccount.AccessState{}, fmt.Errorf("read access state: %w", err)
	}
	return connectedaccount.AccessState{
		UserID:         memberid.From(row.UserID),
		Credential:     encryption.SealedFrom(row.RefreshTokenKeyID, row.RefreshTokenCiphertext),
		NeedsReconnect: row.NeedsReconnect,
		Deactivated:    row.Deactivated,
	}, nil
}

// ReplaceConnectedAccountToken saves next as account accountID's credential if
// current's ciphertext is still the one saved, and returns
// [connectedaccount.ErrCredentialChanged] otherwise.
func (db *DB) ReplaceConnectedAccountToken(ctx context.Context, accountID int64, current, next encryption.Sealed) error {
	replaced, err := sqlc.New(db.pool).ReplaceConnectedAccountToken(ctx, sqlc.ReplaceConnectedAccountTokenParams{
		ID:                     accountID,
		CurrentCiphertext:      current.Reveal(),
		RefreshTokenKeyID:      next.KeyID(),
		RefreshTokenCiphertext: next.Reveal(),
	})
	if err != nil {
		return fmt.Errorf("replace refresh token: %w", err)
	}
	if replaced == 0 {
		return connectedaccount.ErrCredentialChanged
	}
	return nil
}

// MarkConnectedAccountReconnect records at as when account accountID started needing a
// reconnect, keeping an earlier time, if current's ciphertext is still the
// one saved, and returns [connectedaccount.ErrCredentialChanged] otherwise.
func (db *DB) MarkConnectedAccountReconnect(ctx context.Context, accountID int64, current encryption.Sealed, at time.Time) error {
	marked, err := sqlc.New(db.pool).MarkConnectedAccountReconnect(ctx, sqlc.MarkConnectedAccountReconnectParams{
		ID:                accountID,
		CurrentCiphertext: current.Reveal(),
		At:                at,
	})
	if err != nil {
		return fmt.Errorf("mark connected account needs reconnect: %w", err)
	}
	if marked == 0 {
		return connectedaccount.ErrCredentialChanged
	}
	return nil
}

// storedAccountFromRow converts a row with a credential to an account with
// it. List and delete return the same columns, so each row type converts to
// this one.
func storedAccountFromRow(row sqlc.ListConnectedAccountsRow) connectedaccount.StoredAccount {
	return connectedaccount.StoredAccount{
		Account: connectedAccountFromRow(sqlc.InsertConnectedAccountRow{
			ID: row.ID, UserID: row.UserID, Provider: row.Provider, Email: row.Email,
			OauthSubject: row.OauthSubject, NeedsReconnectSince: row.NeedsReconnectSince, CreatedAt: row.CreatedAt,
			Name: row.Name, Color: row.Color,
		}),
		Credential: encryption.SealedFrom(row.RefreshTokenKeyID, row.RefreshTokenCiphertext),
	}
}

// connectedAccountFromRow converts a row to an account. Every query without
// the credential returns the same columns, so each row type converts to this
// one.
func connectedAccountFromRow(row sqlc.InsertConnectedAccountRow) connectedaccount.Account {
	account := connectedaccount.Account{
		ID:                  row.ID,
		UserID:              memberid.From(row.UserID),
		Provider:            provider.Name(row.Provider),
		Email:               row.Email,
		Subject:             row.OauthSubject,
		CreatedAt:           row.CreatedAt,
		Color:               int(row.Color),
		NeedsReconnectSince: row.NeedsReconnectSince,
	}
	if row.Name != nil {
		account.Name = *row.Name
	}
	return account
}

// InsertConnectState locks userID, session sessionID, and userID's account
// accountID, calls create with when each of userID's saved states was
// created, and saves the state create returns for the ones it locked, in one
// transaction; an accountID of 0 locks none and is saved as no account. It
// returns [connectedaccount.ErrDeactivated] when userID is deactivated or
// gone, [connectedaccount.ErrSessionEnded] when the session is gone, and
// [connectedaccount.ErrNotFound] when userID has no such account.
func (db *DB) InsertConnectState(ctx context.Context, userID memberid.ID, sessionID uuid.UUID, accountID int64, create func([]time.Time) (connectedaccount.NewConnectState, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the user, so two starts count each other's states.
		if err := lockMember(ctx, queries, userID); err != nil {
			return err
		}

		// 2. Lock the session, then the account, as the lock order ranks them,
		// so that neither goes before the state naming it is saved. Both come
		// before create decides, so that a throttled user still learns that an
		// account is not theirs.
		_, err := queries.LockConnectStateSession(ctx, sessionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return connectedaccount.ErrSessionEnded
		}
		if err != nil {
			return fmt.Errorf("lock connect state session: %w", err)
		}
		if accountID != 0 {
			_, err := queries.LockConnectStateAccount(ctx, sqlc.LockConnectStateAccountParams{ID: accountID, UserID: userID.Int64()})
			if errors.Is(err, pgx.ErrNoRows) {
				return connectedaccount.ErrNotFound
			}
			if err != nil {
				return fmt.Errorf("lock connect state account: %w", err)
			}
		}

		// 3. Let create count the user's states and decide.
		createdAt, err := queries.ListConnectStateTimes(ctx, userID.Int64())
		if err != nil {
			return fmt.Errorf("list connect state times: %w", err)
		}
		state, err := create(createdAt)
		if err != nil {
			return err
		}

		// 4. Save the state for the user, session, and account locked above.
		// The verifier is saved as it is, not hashed: the callback must send
		// Google the verifier itself. Alone it proves nothing, as Google sends
		// the code it goes with only to the browser that started the flow,
		// and the state lasts minutes.
		params := sqlc.InsertConnectStateParams{
			StateHash:    state.StateHash[:],
			UserID:       userID.Int64(),
			SessionID:    sessionID,
			CodeVerifier: state.CodeVerifier.Reveal(),
			CreatedAt:    state.CreatedAt,
			ExpiresAt:    state.ExpiresAt,
		}
		if accountID != 0 {
			params.AccountID = &accountID
		}
		if err := queries.InsertConnectState(ctx, params); err != nil {
			return fmt.Errorf("insert connect state: %w", err)
		}
		return nil
	})
}

// DeleteExpiredConnectStates deletes up to limit states of any user expiring
// at or before expiredBy, skipping states another transaction holds, and
// returns how many it deleted.
func (db *DB) DeleteExpiredConnectStates(ctx context.Context, expiredBy time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteExpiredConnectStateBatch(ctx, sqlc.DeleteExpiredConnectStateBatchParams{
		ExpiredBy: expiredBy, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired connect states: %w", err)
	}
	return int(deleted), nil
}

// DeleteConnectState deletes the state saved under stateHash and returns
// it, or [connectedaccount.ErrStateInvalid] when there is none.
func (db *DB) DeleteConnectState(ctx context.Context, stateHash [sha256.Size]byte) (connectedaccount.ConnectState, error) {
	row, err := sqlc.New(db.pool).DeleteConnectState(ctx, stateHash[:])
	if errors.Is(err, pgx.ErrNoRows) {
		return connectedaccount.ConnectState{}, connectedaccount.ErrStateInvalid
	}
	if err != nil {
		return connectedaccount.ConnectState{}, fmt.Errorf("delete connect state: %w", err)
	}
	state := connectedaccount.ConnectState{
		StateHash:    stateHash,
		UserID:       memberid.From(row.UserID),
		SessionID:    row.SessionID,
		CodeVerifier: sensitive.NewText(row.CodeVerifier),
		CreatedAt:    row.CreatedAt,
		ExpiresAt:    row.ExpiresAt,
	}
	if row.AccountID != nil {
		state.AccountID = *row.AccountID
	}
	return state, nil
}

// lockMember locks memberID's row, for a write another of the member's
// writes must wait for, or returns [connectedaccount.ErrDeactivated] when
// the member is deactivated or gone: a deactivation ended the session the
// write was checked with.
func lockMember(ctx context.Context, queries *sqlc.Queries, memberID memberid.ID) error {
	deactivated, err := queries.LockMember(ctx, memberID.Int64())
	if errors.Is(err, pgx.ErrNoRows) || err == nil && deactivated {
		return connectedaccount.ErrDeactivated
	}
	if err != nil {
		return fmt.Errorf("lock member: %w", err)
	}
	return nil
}

// ListAccountTokens returns the sealed refresh token of every connected
// account but those that need a reconnect.
func (db *DB) ListAccountTokens(ctx context.Context) ([]connectedaccount.SealedToken, error) {
	rows, err := sqlc.New(db.pool).ListAccountTokens(ctx)
	if err != nil {
		return nil, fmt.Errorf("list connected accounts' tokens: %w", err)
	}
	tokens := make([]connectedaccount.SealedToken, len(rows))
	for i, row := range rows {
		tokens[i] = connectedaccount.SealedToken{
			UserID: memberid.From(row.UserID), AccountID: row.AccountID,
			Credential: encryption.SealedFrom(row.RefreshTokenKeyID, row.RefreshTokenCiphertext),
		}
	}
	return tokens, nil
}

// ListAccountRemovalTokens returns the sealed refresh token of every
// account removal.
func (db *DB) ListAccountRemovalTokens(ctx context.Context) ([]connectedaccount.SealedToken, error) {
	rows, err := sqlc.New(db.pool).ListAccountRemovalTokens(ctx)
	if err != nil {
		return nil, fmt.Errorf("list account removals' tokens: %w", err)
	}
	tokens := make([]connectedaccount.SealedToken, len(rows))
	for i, row := range rows {
		tokens[i] = connectedaccount.SealedToken{
			UserID: memberid.From(row.UserID), AccountID: row.AccountID,
			Credential: encryption.SealedFrom(row.RefreshTokenKeyID, row.RefreshTokenCiphertext),
		}
	}
	return tokens, nil
}
