package meilisearch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	meili "github.com/meilisearch/meilisearch-go"

	"amplop/internal/mail/search"
)

const (
	// taskPollInterval is how often a write asks whether Meilisearch has
	// applied it: the client's own default.
	taskPollInterval = 50 * time.Millisecond

	// taskTimeout is how long a write waits for Meilisearch to apply it.
	// amplop's choice: over four times what the longest write took on a slow
	// disk, since a write also waits behind other members' and, after a
	// change of the settings, behind the work on every member's index. A
	// Meilisearch whose conversion of an older version's data failed answers
	// every request and applies no write
	// (https://www.meilisearch.com/docs/resources/migration/updating, step 4),
	// so without a limit the member's jobs would wait for good.
	taskTimeout = 30 * time.Minute
)

// errIndexMissing is a call that named a member's index which does not
// exist yet: none of the member's mail has been indexed.
var errIndexMissing = errors.New("no such Meilisearch index")

// wait waits for the task a write enqueued, given the write's info and
// error. It returns nil once the task succeeded, and an error naming op
// otherwise, wrapping [errIndexMissing] when the index did not exist, and
// [search.ErrUnavailable] when the task did not end within [taskTimeout].
// That last error names the index too.
//
// DESIGN: it leaves such a task in Meilisearch's queue. Canceling it would
// throw away work that is only slow, and the first write of a job's next try
// waits behind it.
func (i *Index) wait(ctx context.Context, op string, info *meili.TaskInfo, err error) error {
	if err != nil {
		return describe(ctx, op, err)
	}
	limited, cancel := context.WithTimeout(ctx, taskTimeout)
	defer cancel()
	task, err := i.client.WaitForTask(limited, info.TaskUID, taskPollInterval)
	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		// Not the context's error, which stands for the caller's own deadline.
		// The index's name ends in the member's ID ([Index.uid]): an operator
		// counts these lines by member (docker/README.md, "When
		// search does not come back").
		return fmt.Errorf("%s: Meilisearch did not apply task %d of index %s within %s: %w", op, info.TaskUID, info.IndexUID, taskTimeout, search.ErrUnavailable)
	}
	if err != nil {
		return describe(ctx, op, err)
	}
	// NOTE: WaitForTask returns no error for a task that failed or was
	// canceled. The task's message can quote a document, so only its code
	// goes in the error; GET /tasks/<uid> shows the rest.
	switch {
	case task.Status == meili.TaskStatusSucceeded:
		return nil
	case task.Error.Code == meili.APIErrCodeIndexNotFound:
		return fmt.Errorf("%s: Meilisearch task %d: %w", op, info.TaskUID, errIndexMissing)
	}
	return fmt.Errorf("%s: Meilisearch task %d %s: %s", op, info.TaskUID, task.Status, task.Error.Code)
}

// ignoreMissing returns err, or nil when it is [errIndexMissing]: there is
// nothing to delete from an index that does not exist.
func ignoreMissing(err error) error {
	if errors.Is(err, errIndexMissing) {
		return nil
	}
	return err
}

// describe returns err, from the client during op, without the text of
// Meilisearch's reply or the request, which can quote a document or a
// query. It wraps ctx's error instead when ctx is done, [errIndexMissing]
// when the index did not exist, and [search.ErrUnavailable] when
// Meilisearch did not answer, answered that it failed, or kept failing
// after the client's retries ran out.
func describe(ctx context.Context, op string, err error) error {
	// The context first: the client does not document which of its errors
	// carry the context's own.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w", op, ctxErr)
	}
	var clientErr *meili.Error
	switch {
	case !errors.As(err, &clientErr):
		return fmt.Errorf("%s: %w", op, err)
	case clientErr.ErrCode == meili.MaxRetriesExceeded:
		// The client reports it without the last answer's status or code,
		// so only its ErrCode tells it apart.
		return fmt.Errorf("%s: Meilisearch kept failing through %d retries: %w", op, maxRetries, search.ErrUnavailable)
	case clientErr.HasCode(meili.APIErrCodeIndexNotFound):
		return fmt.Errorf("%s: %w", op, errIndexMissing)
	case clientErr.StatusCode >= http.StatusInternalServerError:
		return fmt.Errorf("%s: Meilisearch answered HTTP %d %s: %w", op, clientErr.StatusCode, clientErr.APIError.Code, search.ErrUnavailable)
	case clientErr.StatusCode != 0:
		return fmt.Errorf("%s: Meilisearch answered HTTP %d %s", op, clientErr.StatusCode, clientErr.APIError.Code)
	case clientErr.OriginError != nil:
		// No answer, e.g. a refused connection.
		return fmt.Errorf("%s: %w: %w", op, search.ErrUnavailable, clientErr.OriginError)
	}
	return fmt.Errorf("%s: Meilisearch client error %d", op, clientErr.ErrCode)
}
