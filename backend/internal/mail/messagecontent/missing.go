package messagecontent

import (
	"context"
	"fmt"
)

// ContentMissing reports whether the store holds nothing while a part names
// content: it is then most likely not the store that content was saved in,
// e.g. an empty folder where a disk is not mounted. A store that can't be
// listed is logged and not reported missing. It returns storage's error, or
// ctx's.
//
// DESIGN: a listing that fails is no error, since the caller only warns: a
// disk that can't read one folder costs the content in it, never the start.
func (s *Service) ContentMissing(ctx context.Context) (bool, error) {
	// The store first: a listing ends at the first content it finds. The
	// cutoff lies a year ahead, so content counts however old it is, and
	// also when a clock since set back dated it up to a year from now.
	for _, err := range s.store.ListOlder(ctx, s.now().AddDate(1, 0, 0)) {
		if ctx.Err() != nil {
			return false, fmt.Errorf("look for stored content: %w", ctx.Err())
		}
		if err != nil {
			s.logger.WarnContext(ctx, "stored message content can't be listed", "err", err)
		}
		return false, nil
	}
	return s.storage.NamesContent(ctx)
}
