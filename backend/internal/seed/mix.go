package seed

import "time"

// What the mail is made of: a person's own mail, not a workplace's. Every
// share is of 100. Each constant names its source, or says that it is a pick
// of amplop's own and why.
//
// DESIGN: No study found measured a person's own mailbox as it is kept, only
// the mail a provider delivers and the mailboxes of workplaces. Where these
// differ, or say nothing, the mix takes what costs amplop more, so that a
// measurement does not flatter it. Sizes are the exception: a notice's HTML
// and the largest attachments are smaller than the sources', each for the
// reason beside it. What a source says of a whole mailbox follows from
// several constants, so no constant holds the source's number: the comments
// say what the mix comes to, for a member with 100,000 messages and 10 GB
// (counted 2026-12-27).

// The dates of the mail, a pick: ten years, since mail older than a few
// months stays too. Both days are fixed, so the same numbers give the same
// mail on any day.
var (
	firstDay = time.Date(2016, time.December, 1, 0, 0, 0, 0, time.UTC)
	lastDay  = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
)

// Conversations.
const (
	// noticeShare is, of conversations, those of one message from a service,
	// not a person. It makes 88 of 100 received messages, since
	// conversations between people are longer. Of the mail Yahoo's users
	// received, spam left out, 90 were from machines (Grbovic and others,
	// 2014, https://arxiv.org/abs/1606.09296).
	noticeShare = 92

	// answeredShare is, of the other conversations, those with more than one
	// message. A pick: of messages between people, 86 of 100 are then in a
	// conversation of more. That is above the 62 of the Enron mail (Klimt and
	// Yang, 2004,
	// https://nl.ijs.si/janes/wp-content/uploads/2014/09/klimtyang04a.pdf)
	// and far above the 16 of IBM's employees (Whittaker and others, 2011,
	// https://doi.org/10.1145/1978942.1979457), since a list and an opened
	// conversation cost more the longer it is.
	answeredShare = 60

	// mostShort is the most messages of an answered conversation that is not
	// a long one; fewer are more likely. A pick: in the Enron mail the
	// median was 2 messages and the mean 4 (the same paper).
	mostShort = 4

	// longShare is, of the answered conversations, those that go on for up to
	// longestExtra messages more. A pick: no source gives the longest, and an
	// opened conversation should be measured at a length that costs.

	longShare    = 10
	longestExtra = 35

	// startedShare is, of conversations between people, those the member
	// wrote first in. A pick: with the answers it makes 10 of 100 messages
	// sent. At one company 30 of 100 kept messages were (Fisher and others,
	// 2006, the paper inboxShare names), and at another 3 were sent for 15
	// received a day (median, Karagiannis and Vojnovic, 2008,
	// https://microsoft.com/en-us/research/wp-content/uploads/2016/02/tr-2008-76.pdf).
	// The many notices put both out of reach.
	startedShare = 40

	// shortestGap is the least time between a message and its answer. A pick:
	// time to read the one and write the other.
	shortestGap = 5 * time.Minute

	// longestGap is the most time between the two. A pick: two days, so that
	// other mail comes in between, as in a real list.
	longestGap = 48 * time.Hour
)

// Places and flags.
const (
	// spamShare and trashShare are, of conversations, those whose received
	// messages are in the spam or in the trash. Picks, so that each of the two
	// lists has pages. Gmail deletes both after 30 days
	// (https://support.google.com/mail/answer/7015314); here both span all
	// the years, for the same reason.

	spamShare  = 3
	trashShare = 2

	// inboxShare is, of the other received messages, those in the inbox; the
	// rest is archived. A pick: it puts 51 of 100 messages in the inbox. At
	// one company it was 8 (Fisher and others, 2006,
	// https://www.microsoft.com/en-us/research/wp-content/uploads/2006/11/p309-fisher.pdf),
	// but the inbox is the first list amplop shows, and a large one costs more.
	inboxShare = 60

	// importantShare is, of messages between people, those Gmail marks as
	// important. A pick: Google publishes no share, and some must have the
	// mark for its mailbox to hold mail.
	importantShare = 30

	// labeledShare is, of conversations, those with one of the member's own
	// labels. A pick, so that each label has mail. Of Yahoo's users 70 of 100
	// have no folder at all (the 2014 paper above).
	labeledShare = 25

	// unreadShare is of received messages. Of the messages in 600 inboxes at
	// a company, 16 of 100 were unread, on average (the 2006 paper above).
	unreadShare = 15

	// starredShare is of messages. A pick, so that the starred list has
	// pages.
	starredShare = 1
)

// Bodies.
const (
	// plainShare is, of messages between people, those of plain text alone,
	// with no HTML. A pick: most mail programs send both, and amplop shows the
	// two in different ways.
	plainShare = 20

	// mostTexts is how many of the archive's texts a notice holds at most. A
	// pick: a newsletter has several items.
	mostTexts = 3

	// peopleCount and serviceCount are how many people and services write to
	// one member. Picks, large enough that a search for a sender has many
	// to tell apart.

	peopleCount  = 400
	serviceCount = 300

	// smallestNotice and largestNotice are the bytes of a notice's HTML. A
	// pick: half are under 38 KB. Of 496 newsletters of online stores half
	// were under 53 KB, and 9 of 10 under 94 KB (EmailStitch, December 2026,
	// https://emailstitch.com/blog/gmail-clipped-message/), but a notice
	// stands for receipts and alerts too, which are shorter.

	smallestNotice = 15_000
	largestNotice  = 60_000
)

// Attachments.
const (
	// attachedShare is, of messages between people, those with an attachment.
	// Of the mail of corporate users 29 of 100 had one (Network World, 12 June
	// 2008,
	// https://networkworld.com/article/2280486/the-impact-of-attachments-on-e-mail-systems.html).
	attachedShare = 29

	// noticeAttachedShare is, of notices, those with one PDF. A pick: bills
	// and tickets come with one, most notices with none. At 5 they hold 18 of
	// 100 bytes of all attachments, so most stay between people.
	noticeAttachedShare = 5

	// mostAttachments is how many files a message holds at most; fewer are
	// more likely. A pick: 75 of 100 messages between people with files hold
	// one or two, and the others a list to open and download from.
	mostAttachments = 4

	// largestAttached is the most bytes the attachments of one message may
	// hold: Gmail takes no message above 25 MB
	// (https://support.google.com/mail/answer/6584).
	largestAttached = 25_000_000
)

// pdf is the kind a notice attaches, in [attachmentKinds].
const pdf = 1

// attachmentKinds are the kinds of files a message can have. smallest is the
// least a file weighs before [scale], and each of doublings doublings is as
// likely.
//
// DESIGN: The kinds, shares, and weights are picks: no study found gives the
// files of a mailbox by kind. Half the attachments come out under 191 KB. In
// the Enron mail, of about 2001, it was 99 KB
// (https://arxiv.org/pdf/2604.15641), before phones sent photos. Files over
// 5 MB are rarer than in the 2008 article attachedShare names: there 19 of
// 100 messages with files passed it, here 75 of 14,916 files do. As many as
// there, some 1,900 messages, would take over 9 GB, and the texts leave 7 of
// the 10. Most kinds do not compress, as in the real files, so amplop's own
// packing saves little of them.
var attachmentKinds = []struct {
	share     int // of attachments
	name      string
	mediaType string
	packed    bool // its bytes do not compress
	smallest  int64
	doublings int
}{
	{35, "photo-%d.jpg", "image/jpeg", true, 200_000, 5},
	{35, "document-%d.pdf", "application/pdf", true, 30_000, 7},
	{15, "report-%d.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", true, 15_000, 6},
	{10, "table-%d.csv", "text/csv", false, 50_000, 6},
	{5, "files-%d.zip", "application/zip", true, 200_000, 7},
}
