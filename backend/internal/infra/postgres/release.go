package postgres

// release is a release of amplop as this program's facts name one.
type release struct {
	// name is the release's tag, e.g. "v0.1.0".
	name string
	// newestMigration is the number of the release's newest migration file.
	newestMigration int64
}

// previousRelease is the last release published before this one: the oldest
// that may run on a database this one has updated. A tag whose release failed
// was never published and does not count: naming it would keep out the release
// operators go back to. Empty: none was published before. The commit that cuts
// a release sets it.
var previousRelease = release{}

// installFirst lists the published releases whose migrations a database must
// have before this one may update it, oldest first. The check sees only
// migration numbers: a release listed here needs a migration of its own, and
// the check cannot see whether its update finished. The commit that cuts a
// release sets it.
var installFirst = []release{}

// postgresMajor is the PostgreSQL this release runs on, the major of the
// image in the release's compose.yaml, which every test starts too.
const postgresMajor = 18
