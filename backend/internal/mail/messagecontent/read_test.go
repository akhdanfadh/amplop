package messagecontent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// endingStore stands for a slow disk: the request's time runs out, by its
// end, while a stream is read. No real folder is slow on demand. As
// [Store.Get] allows, a stream fails once the context it was asked with has
// ended. It keeps the streams it gave, in order.
type endingStore struct {
	Store
	end     context.CancelFunc
	streams []*endingStream
}

func (s *endingStore) Get(ctx context.Context, _ Ref) (io.ReadCloser, error) {
	stream := &endingStream{ctx: ctx, end: s.end, content: strings.NewReader("whole")}
	s.streams = append(s.streams, stream)
	return stream, nil
}

// endingStream is a stream of [endingStore] that remembers its Close.
type endingStream struct {
	ctx     context.Context // the one Get got, which may end the stream
	end     context.CancelFunc
	content io.Reader
	closed  bool
}

func (s *endingStream) Read(p []byte) (int, error) {
	s.end()
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.content.Read(p)
}

func (s *endingStream) Close() error {
	s.closed = true
	return nil
}

// A request whose time runs out while the content is checked still sends
// it: the check goes on to its end, as the next try would begin it again.
// The check leaves no file open.
func TestOpenOutlastsContext(t *testing.T) {
	// Given a store whose first whole read outlasts the request.
	ctx, end := context.WithCancel(t.Context())
	store := &endingStore{end: end}
	s := &Service{store: store}

	// When content is opened.
	content, err := s.open(ctx, Message{ID: uuid.New(), AccountID: 42}, Part{ID: "0", BlobID: uuid.New()})

	// Then the content is given though the request's time is over, and only
	// its own stream is still open.
	require.NoError(t, err)
	require.Error(t, ctx.Err(), "the check ended the context")
	got, err := io.ReadAll(content)
	require.NoError(t, err)
	assert.Equal(t, "whole", string(got))
	require.Len(t, store.streams, 2, "the check's stream, and the content's")
	assert.True(t, store.streams[0].closed, "the check's stream is closed")
	assert.False(t, store.streams[1].closed, "the caller closes the content")
}

// A request whose time is over before the content is checked reads nothing:
// the check, which goes on to its end, would work for nobody.
func TestOpenAfterContext(t *testing.T) {
	// Given a request that is over.
	ctx, end := context.WithCancel(t.Context())
	end()
	store := &endingStore{end: end}
	s := &Service{store: store}

	// When content is opened.
	_, err := s.open(ctx, Message{ID: uuid.New(), AccountID: 42}, Part{ID: "0", BlobID: uuid.New()})

	// Then the request's own error comes back, and the store gave no stream.
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, store.streams)
}

// Content the store can't give is fetched again, and a warning names it
// when it is stored. A caller that gave up starts no fetch and logs none:
// its error says nothing of the content.
func TestReadFailure(t *testing.T) {
	ended, end := context.WithCancel(t.Context())
	end()
	for name, c := range map[string]struct {
		ctx     context.Context
		err     error
		want    error
		warning bool
	}{
		"not stored":              {ctx: t.Context(), err: fmt.Errorf("get: %w", ErrNotStored), want: errNoContent},
		"damaged":                 {ctx: t.Context(), err: fmt.Errorf("read: %w", ErrDamaged), want: errNoContent, warning: true},
		"the disk's own error":    {ctx: t.Context(), err: errors.New("input/output error"), want: errNoContent, warning: true},
		"the caller gave up":      {ctx: ended, err: context.Canceled, want: context.Canceled},
		"damage after it gave up": {ctx: ended, err: ErrDamaged, want: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a service that logs.
			var logs bytes.Buffer
			s := &Service{logger: slog.New(slog.NewTextHandler(&logs, nil))}
			message, part := Message{ID: uuid.New(), AccountID: 42}, Part{ID: "0", BlobID: uuid.New()}

			// When the store answers with an error.
			got := s.readFailure(c.ctx, message, part, c.err)

			// Then the caller learns whether to fetch, and the log names what
			// can't be read.
			require.ErrorIs(t, got, c.want)
			assert.Equal(t, errors.Is(c.want, errNoContent), errors.Is(got, errNoContent))
			if !c.warning {
				assert.Empty(t, logs.String())
				return
			}
			assert.Contains(t, logs.String(), `level=WARN msg="stored message content can't be read" account_id=42 message_id=`+message.ID.String()+" blob_id="+part.BlobID.String())
		})
	}
}

// A text past the clip is cut at a character's start, so a view never
// shows half a character.
func TestClip(t *testing.T) {
	// "é" takes two bytes and "€" three.
	full := strings.Repeat("a", TextClip)
	for name, c := range map[string]struct {
		text    string
		want    int // the length of the text left
		clipped bool
	}{
		"empty":                    {"", 0, false},
		"as long as the clip":      {full, TextClip, false},
		"one byte past":            {full + "a", TextClip, true},
		"a character starts there": {full + "é", TextClip, true},
		"inside two bytes":         {full[1:] + "é", TextClip - 1, true},
		"inside three bytes":       {full[2:] + "€", TextClip - 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, clipped := clip([]byte(c.text))

			assert.Equal(t, c.clipped, clipped)
			assert.Equal(t, c.text[:c.want], string(got))
		})
	}
}
