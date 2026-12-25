package folder

import (
	"path"
	"strconv"
	"strings"

	"uuid"

	"amplop/internal/mail/messagecontent"
)

// syncedFolder holds the content of synced messages, which the provider
// can give again.
const syncedFolder = "synced"

// shardLength is how many characters of a blob ID name its shard, the
// folder between the account and the file. Two hexadecimal digits make 256
// shards, so an account with 300,000 files has some 1,200 in each.
const shardLength = 2

// contentPath returns the path of ref's file in amplop's folder.
//
// DESIGN: The shard is the blob ID's end, which is random in version 4,
// which [uuid.New] returns today, and in version 7. A version 7 ID starts
// with its time, so its start would put years of content in one shard
// (RFC 9562, sections 5.4 and 5.7).
func contentPath(ref messagecontent.Ref) string {
	id := ref.ID.String()
	return path.Join(accountPath(ref.Account), id[len(id)-shardLength:], id)
}

// accountPath returns the path of the folder that holds account's content.
func accountPath(account int64) string {
	return path.Join(syncedFolder, strconv.FormatInt(account, 10))
}

// parseContentPath returns the ref whose [contentPath] is name, and false
// when no ref has it.
func parseContentPath(name string) (messagecontent.Ref, bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 {
		return messagecontent.Ref{}, false
	}
	account, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return messagecontent.Ref{}, false
	}
	id, err := uuid.Parse(parts[3])
	if err != nil {
		return messagecontent.Ref{}, false
	}
	ref := messagecontent.Ref{Account: account, ID: id}
	// Other spellings, e.g. 01 or an upper-case ID, parse to a ref whose
	// path differs, so deleting that ref would leave this file.
	if contentPath(ref) != name {
		return messagecontent.Ref{}, false
	}
	return ref, true
}
