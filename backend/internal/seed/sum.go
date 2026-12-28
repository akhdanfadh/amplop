package seed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"runtime"

	"golang.org/x/sync/errgroup"

	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
)

// sumMail returns the SHA-256 of the mail of boxes in round: of every
// mailbox, message, and part, and every content with its name and size, that
// [mailboxes], [mailbox.message], and [mailbox.parts] return. It leaves boxes
// as they are.
//
// DESIGN: [Seeder.write] stores what these three return and adds nothing to
// it, so whatever decides how the mail looks belongs in them. The sum takes
// what they return, never what they make it from: a step in between, e.g.
// how a text becomes HTML, could then make other mail under the same sum. It
// is of one round, that of the mail a run finds or is about to make, so no
// sum has to foresee a later change.
func sumMail(ctx context.Context, boxes []*mailbox, round int) (string, error) {
	sum := sha256.New()
	for _, m := range mailboxes() {
		addMailbox(sum, m)
	}
	for _, box := range boxes {
		in := *box
		in.round = round
		// Each message has a sum of its own, so that every core makes some.
		sums := make([][sha256.Size]byte, len(in.plan))
		group, ctx := errgroup.WithContext(ctx)
		group.SetLimit(runtime.GOMAXPROCS(0))
		for n := range in.plan {
			group.Go(func() error {
				if err := ctx.Err(); err != nil {
					return err
				}
				root, contents, err := in.parts(n)
				if err != nil {
					return err
				}
				one := sha256.New()
				addMessage(one, in.message(n))
				addPart(one, root, "")
				for _, c := range contents {
					fmt.Fprintf(one, "%s %d\n", c.id, c.size) //nolint:errcheck // A hash never fails (hash.Hash).
					io.Copy(one, c.bytes)                     //nolint:errcheck // Bytes in memory, and a hash never fails (hash.Hash).
				}
				one.Sum(sums[n][:0])
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return "", err
		}
		for _, one := range sums {
			sum.Write(one[:])
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// The functions below add every field the tool fills to sum, each by its
// name: an encoder of mailsync.Message or messagecontent.Part would give the
// same mail another sum after any change of that type.

func addMailbox(sum hash.Hash, m mailsync.Mailbox) {
	fmt.Fprintf(sum, "%q %q %q %q %q\n", m.ProviderID, m.Name, m.ProviderParentID, m.Role, m.MadeBy) //nolint:errcheck // A hash never fails (hash.Hash).
}

func addMessage(sum hash.Hash, m mailsync.Message) {
	fmt.Fprintf(sum, "%q %q %d %q %q %q %q %q %t %t %q %d\n", m.ProviderID, m.ThreadID, m.InternalDate.UnixNano(), m.Subject, m.Preview, //nolint:errcheck // A hash never fails (hash.Hash).
		m.MessageID, m.InReplyTo, m.References, m.Seen, m.Flagged, m.MailboxProviderIDs, m.Version)
	for _, field := range []struct {
		name      string
		addresses []mailsync.Address
	}{{"from", m.From}, {"reply to", m.ReplyTo}, {"to", m.To}, {"cc", m.CC}} {
		for _, address := range field.addresses {
			fmt.Fprintf(sum, "%s %q %q\n", field.name, address.Name, address.Address) //nolint:errcheck // A hash never fails (hash.Hash).
		}
	}
}

// addPart adds part and each part under it to sum. path is where part
// stands in its message's tree, e.g. ".1.0" for the first part of the
// second.
func addPart(sum hash.Hash, part messagecontent.Part, path string) {
	fmt.Fprintf(sum, "%q %q %q %q %q %q %q %q %q %d %s\n", path, part.ID, part.Kind, part.MediaType, part.Charset, part.Filename, //nolint:errcheck // A hash never fails (hash.Hash).
		part.Disposition, part.ContentID, part.Start, part.Size, part.BlobID)
	for i, under := range part.Parts {
		addPart(sum, under, fmt.Sprintf("%s.%d", path, i))
	}
}
