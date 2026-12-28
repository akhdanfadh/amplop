package seed

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"math/rand/v2"
	"net/textproto"
	"slices"
	"strings"
	"unicode"
	"uuid"

	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
)

// mailbox is one member's made-up mail.
type mailbox struct {
	member int
	plan   []planned
	texts  []Text // every member's
	offset int    // the number in texts of the mailbox's first
	files  int    // of all its content
	// round is how often every message changed since it was made. Each round
	// adds a word to every subject and turns around the words of each line
	// of every text, which keeps every length.
	round int
}

// content is one part's bytes to store, under the ID its part names.
type content struct {
	id    uuid.UUID
	bytes io.ReadSeeker
	size  int64
}

// original returns the mailbox's text n as the archive has it.
func (b *mailbox) original(n int) Text { return b.texts[(b.offset+n)%len(b.texts)] }

// text returns the mailbox's text n as its round has it.
func (b *mailbox) text(n int) Text {
	t := b.original(n)
	if b.round%2 == 0 {
		return t
	}
	lines := strings.Split(t.Body, "\n")
	for i, line := range lines {
		lines[i] = turnAround(line)
	}
	return Text{Subject: t.Subject, Body: strings.Join(lines, "\n")}
}

// turnAround returns line with its words, and the spaces between them, in
// the opposite order.
func turnAround(line string) string {
	letters := []rune(line)
	slices.Reverse(letters)
	for start := 0; start < len(letters); start++ {
		end := start
		for end < len(letters) && !unicode.IsSpace(letters[end]) {
			end++
		}
		slices.Reverse(letters[start:end])
		start = end
	}
	return string(letters)
}

// subject returns the subject of message n: that of its conversation's
// first text, with a word more for a changed one.
func (b *mailbox) subject(n int) string {
	first := n
	for b.plan[first].answers >= 0 {
		first = b.plan[first].answers
	}
	subject := b.original(b.plan[first].text).Subject
	if first != n && !strings.HasPrefix(strings.ToLower(subject), "re:") {
		subject = "Re: " + subject
	}
	if b.round > 0 {
		subject = strings.TrimSpace(fmt.Sprintf("%s changed%d", subject, b.round))
	}
	return subject
}

var (
	firstNames = strings.Fields("Ada Bima Carla Dewi Elif Farid Grace Hugo Indra Jonas Kemal Lina Mateo Nadia Omar Priya Quinn Rosa Sami Tara Umar Vera Wira Ximena Yusuf Zoe")
	lastNames  = strings.Fields("Adler Baker Castro Dharma Eriksen Fischer Gupta Haddad Ito Jensen Kusuma Lopez Moreau Nakamura Okafor Pratama Quiroga Rossi Santoso Tanaka Usman Vogel Wijaya Xu Yilmaz Zhou")
	services   = strings.Fields("bank shop travel news calendar cloud store school gym energy phone library tickets parcels recipes")
	labels     = strings.Fields("Family Work Work/Projects Work/Invoices Travel Receipts House School Health Reading")
	categories = strings.Fields("CATEGORY_PROMOTIONS CATEGORY_UPDATES CATEGORY_SOCIAL CATEGORY_FORUMS")
)

// personal is Gmail's category of mail that fits none of the others, mail
// between people for one.
const personal = "CATEGORY_PERSONAL"

// address returns member's address, which is also their sign-in and the
// address of their connected account. No address of the mail can be anyone's:
// .example is reserved (RFC 2606, section 2).
func address(member int) string { return fmt.Sprintf("member%d@amplop.example", member+1) }

func person(n int) mailsync.Address {
	first, last := firstNames[n%len(firstNames)], lastNames[n/len(firstNames)%len(lastNames)]
	return mailsync.Address{Name: first + " " + last, Address: strings.ToLower(first+"."+last) + "@people.example"}
}

func service(n int) mailsync.Address {
	name, number := services[n%len(services)], n/len(services)+1
	return mailsync.Address{
		Name:    fmt.Sprintf("%s%s %d", strings.ToUpper(name[:1]), name[1:], number),
		Address: fmt.Sprintf("notices@%s%d.example", name, number),
	}
}

func messageID(member, n int) string { return fmt.Sprintf("<%d.%d@mail.example>", member+1, n) }

// mailboxes returns the mailboxes of every account, as mailboxesOf in
// internal/mail/provider/google/mailbox.go makes them of Gmail's labels.
func mailboxes() []mailsync.Mailbox {
	made := []mailsync.Mailbox{
		{ProviderID: "INBOX", Name: "INBOX", Role: mailsync.RoleInbox, MadeBy: mailsync.MadeByProvider},
		{ProviderID: "SENT", Name: "SENT", Role: mailsync.RoleSent, MadeBy: mailsync.MadeByProvider},
		{ProviderID: "DRAFT", Name: "DRAFT", Role: mailsync.RoleDrafts, MadeBy: mailsync.MadeByProvider},
		{ProviderID: "SPAM", Name: "SPAM", Role: mailsync.RoleJunk, MadeBy: mailsync.MadeByProvider},
		{ProviderID: "TRASH", Name: "TRASH", Role: mailsync.RoleTrash, MadeBy: mailsync.MadeByProvider},
		{ProviderID: "IMPORTANT", Name: "IMPORTANT", Role: mailsync.RoleImportant, MadeBy: mailsync.MadeByProvider},
	}
	for _, category := range append([]string{personal}, categories...) {
		made = append(made, mailsync.Mailbox{ProviderID: category, Name: category, MadeBy: mailsync.MadeByProvider})
	}
	for _, label := range labels {
		parent, name, nested := strings.Cut(label, "/")
		mailbox := mailsync.Mailbox{ProviderID: "Label_" + label, Name: label, MadeBy: mailsync.MadeByMember}
		if nested {
			mailbox.Name, mailbox.ProviderParentID = name, "Label_"+parent
		}
		made = append(made, mailbox)
	}
	return made
}

// message returns the metadata of message n, as a sync would save it.
func (b *mailbox) message(n int) mailsync.Message {
	p := b.plan[n]
	c := rand.New(random(b.member, "conversation", p.conversation))
	other := person(c.IntN(peopleCount))
	if p.notice {
		other = service(c.IntN(serviceCount))
	}
	place, category := c.IntN(100), categories[c.IntN(len(categories))]
	labeled, label := share(c, labeledShare), "Label_"+labels[c.IntN(len(labels))]

	m := mailsync.Message{
		ProviderID:   providerID(n),
		ThreadID:     fmt.Sprintf("%016x", p.conversation+1),
		InternalDate: p.at,
		Subject:      b.subject(n),
		From:         []mailsync.Address{other},
		To:           []mailsync.Address{{Name: fmt.Sprintf("Member %d", b.member+1), Address: address(b.member)}},
		Preview:      preview(b.text(p.text).Body),
		MessageID:    messageID(b.member, n),
		Version:      uint64(b.round) + 1,
	}
	for at := p.answers; at >= 0; at = b.plan[at].answers {
		m.References = append(m.References, messageID(b.member, at))
	}
	slices.Reverse(m.References)
	if p.answers >= 0 {
		m.InReplyTo = []string{messageID(b.member, p.answers)}
	}

	r := rand.New(random(b.member, "flags", n))
	m.Seen, m.Flagged = p.outgoing || !share(r, unreadShare), share(r, starredShare)
	in := func(mailbox string) { m.MailboxProviderIDs = append(m.MailboxProviderIDs, mailbox) }
	switch {
	case p.outgoing:
		m.From, m.To = m.To, m.From
		in("SENT")
	case place < spamShare:
		in("SPAM")
		return m
	case place < spamShare+trashShare:
		in("TRASH")
		return m
	case share(r, inboxShare):
		in("INBOX")
	}
	if p.notice {
		in(category)
	} else {
		if !p.outgoing {
			in(personal)
		}
		if share(r, importantShare) {
			in("IMPORTANT")
		}
	}
	if labeled {
		in(label)
	}
	return m
}

// preview returns the start of body on one line, as Gmail's snippet is.
func preview(body string) string {
	// Picks. Google gives a snippet no length, only "a short part of the
	// message text"
	// (https://developers.google.com/workspace/gmail/api/reference/rest/v1/users.messages);
	// 200 characters are some 30 words, enough to tell a message by. The
	// first 2,000 bytes hold as many in all but odd bodies, and spare
	// splitting a long one.
	const length, read = 200, 2_000
	line := []rune(strings.Join(strings.Fields(strings.ToValidUTF8(body[:min(len(body), read)], "")), " "))
	return string(line[:min(len(line), length)])
}

// parts returns the part tree of message n, as a sync would save it, and
// the content of each of its parts.
func (b *mailbox) parts(n int) (messagecontent.Part, []content, error) {
	received, contents := b.bodies(n)
	if files := b.plan[n].attachments; len(files) > 0 {
		received = messagecontent.Received{MediaType: "multipart/mixed", Parts: []messagecontent.Received{received}}
		for i, file := range files {
			kind, id := attachmentKinds[file.kind], fmt.Sprint(i+1)
			received.Parts = append(received.Parts, messagecontent.Received{
				ID: id, MediaType: kind.mediaType, Filename: fmt.Sprintf(kind.name, n), Size: file.size,
				Header: textproto.MIMEHeader{"Content-Disposition": {"attachment"}},
			})
			contents = append(contents, content{id: b.blobID(n, id), bytes: bytes.NewReader(b.file(n, i)), size: file.size})
		}
	}
	// amplop's own rules say what kind each part is.
	root, _, err := messagecontent.Parse(received)
	if err != nil {
		return messagecontent.Part{}, nil, fmt.Errorf("parse a made message: %w", err)
	}
	b.nameContent(&root, n)
	return root, contents, nil
}

// file returns the bytes of attachment i of message n.
func (b *mailbox) file(n, i int) []byte {
	file := b.plan[n].attachments[i]
	if !attachmentKinds[file.kind].packed {
		return b.table(b.plan[n].text+i, file.size)
	}
	raw := make([]byte, file.size)
	random(b.member, fmt.Sprint("file ", i), n).Read(raw) //nolint:errcheck // Never fails (its doc comment).
	return raw
}

// nameContent gives part, of message n, and each part under it the ID its
// content is stored under.
func (b *mailbox) nameContent(part *messagecontent.Part, n int) {
	if part.Kind != messagecontent.KindMultipart {
		part.BlobID = b.blobID(n, part.ID)
	}
	for i := range part.Parts {
		b.nameContent(&part.Parts[i], n)
	}
}

// bodies returns the part or parts of message n that hold its text, and
// their content. They are the first part of a message with attachments, and
// the whole of one without.
func (b *mailbox) bodies(n int) (messagecontent.Received, []content) {
	p := b.plan[n]
	r := rand.New(random(b.member, "body", n))
	id, under := "", ""
	if len(p.attachments) > 0 {
		id, under = "0", "0."
	}
	var contents []content
	text := func(id, mediaType, body string) messagecontent.Received {
		contents = append(contents, content{id: b.blobID(n, id), bytes: strings.NewReader(body), size: int64(len(body))})
		return messagecontent.Received{
			ID: id, MediaType: mediaType, Size: int64(len(body)),
			Header: textproto.MIMEHeader{"Content-Type": {mediaType + "; charset=utf-8"}},
		}
	}

	var body messagecontent.Received
	switch words := b.text(p.text).Body; {
	case p.notice:
		body = text(id, "text/html", b.noticeHTML(n, r))
	case share(r, plainShare):
		body = text(id, "text/plain", words)
	default:
		body = messagecontent.Received{ID: id, MediaType: "multipart/alternative", Parts: []messagecontent.Received{
			text(under+"0", "text/plain", words),
			text(under+"1", "text/html", personHTML(words)),
		}}
	}
	return body, contents
}

// blobID returns the ID the content of message n's part partID is stored
// under, a version 4 UUID (RFC 9562, section 5.4). It is the same on every
// run, so content stored again replaces what a stopped seeding, or the round
// before, left.
func (b *mailbox) blobID(n int, partID string) uuid.UUID {
	var id uuid.UUID
	random(b.member, "blob "+partID, n).Read(id[:]) //nolint:errcheck // Never fails (its doc comment).
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	return id
}

// table returns size bytes of comma-separated lines, made of the texts from
// number first on.
func (b *mailbox) table(first int, size int64) []byte {
	var out bytes.Buffer
	for row := 0; int64(out.Len()) < size; row++ {
		words := strings.Fields(b.original(first + row).Body)
		for line := range slices.Chunk(words, 8) {
			fmt.Fprintf(&out, "%d,%s\n", row, strings.Join(line, ","))
		}
	}
	return out.Bytes()[:size]
}

// personHTML returns body as a mail program writes a person's words.
func personHTML(body string) string {
	var out strings.Builder
	out.WriteString(`<div dir="ltr">`)
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		if line == "" {
			line = "<br>"
		} else {
			line = html.EscapeString(line)
		}
		out.WriteString("<div>" + line + "</div>\n")
	}
	out.WriteString("</div>")
	return out.String()
}

// noticeHTML returns message n as a service writes one: its texts line by
// line in nested tables with their styles inline, up to a drawn size, and
// empty rows for what the texts leave of it.
func (b *mailbox) noticeHTML(n int, r *rand.Rand) string {
	p := b.plan[n]
	size := smallestNotice + r.IntN(largestNotice-smallestNotice)
	color := fmt.Sprintf("#%06x", r.IntN(1<<24))
	var out strings.Builder
	out.WriteString(`<!DOCTYPE html><html><head><meta charset="utf-8"><style>body{margin:0;padding:0}.card{border-radius:8px}@media (max-width:600px){.card{width:100%!important}}</style></head><body><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"><tbody>`)
	row := func(cell string) {
		if out.Len() >= size {
			return
		}
		out.WriteString(`<tr><td align="left" style="padding:8px 24px;font-family:Arial,Helvetica,sans-serif;font-size:14px;line-height:20px;color:` + color + `"><table role="presentation" class="card" width="600" cellpadding="0" cellspacing="0" border="0"><tbody><tr><td style="padding:0 0 12px 0;border-bottom:1px solid #dddddd">` + cell + "</td></tr></tbody></table></td></tr>\n")
	}
	for i := range p.texts {
		one := b.text(p.text + i)
		row(`<h2 style="margin:0;font-size:20px;line-height:28px">` + html.EscapeString(one.Subject) + "</h2>")
		for line := range strings.Lines(one.Body) {
			if line = strings.TrimSpace(line); line != "" {
				row(html.EscapeString(line))
			}
		}
	}
	for out.Len() < size {
		row(`<div style="height:12px;line-height:12px;font-size:0">&nbsp;</div>`)
	}
	out.WriteString("</tbody></table></body></html>")
	return out.String()
}
