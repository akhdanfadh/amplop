// Command amplop-seed fills a new, empty amplop with made-up members and
// mail, to measure amplop on. No release holds it; measure/README.md says
// how to run it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/signal"
	"syscall"

	"amplop/internal/infra/config"
	"amplop/internal/infra/logging"
	"amplop/internal/infra/postgres"
	"amplop/internal/seed"
	"amplop/internal/util/microtime"
)

// envArchive names the only setting that is this command's own: it reads
// the database's and the content folder's as amplop does.
const envArchive = "AMPLOP_SEED_ARCHIVE"

// commit is the commit the tool was built from, which its build sets.
var commit string

// trySize is the size whose texts are made up.
const trySize = "try"

// sizes are the numbers with a name.
var sizes = map[string]seed.Numbers{
	// Few messages, yet some of every kind: to try the measuring run without
	// the archive, never to measure.
	trySize: {Members: 5, Messages: 300, Bytes: 10_000_000},
	// Small enough to try on a laptop.
	"laptop": {Members: 5, Messages: 2_000, Bytes: 200_000_000},
	// The size amplop is built for.
	"target": {Members: 5, Messages: 100_000, Bytes: 10_000_000_000},
}

const usage = `usage:
  amplop-seed fill --size try|laptop|target
  amplop-seed fill --members <count> --messages <each member's> --gigabytes <each member's>
  amplop-seed change-mail`

var errUsage = errors.New(usage)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run executes one command.
func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "fill":
		numbers, words, err := parseNumbers(args[1:])
		if err != nil {
			return err
		}
		return withSeeder(ctx, func(ctx context.Context, s *seed.Seeder) error { return s.Fill(ctx, numbers, words) })
	case "change-mail":
		if len(args) > 1 {
			return errUsage
		}
		return withSeeder(ctx, func(ctx context.Context, s *seed.Seeder) error { return s.Change(ctx) })
	default:
		return errUsage
	}
}

// parseNumbers returns the numbers args give, a named size or all three, and
// whose words their mail is made of, or [errUsage].
func parseNumbers(args []string) (seed.Numbers, seed.Words, error) {
	flags := flag.NewFlagSet("fill", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // The usage text says it all.
	size := flags.String("size", "", "")
	members := flags.Int("members", 0, "")
	messages := flags.Int("messages", 0, "")
	gigabytes := flags.String("gigabytes", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		return seed.Numbers{}, 0, errUsage
	}
	own := *members != 0 || *messages != 0 || *gigabytes != ""
	if *size != "" {
		numbers, known := sizes[*size]
		if !known || own {
			return seed.Numbers{}, 0, errUsage
		}
		if *size == trySize {
			return numbers, seed.MadeUpWords, nil
		}
		return numbers, seed.ArchiveWords, nil
	}
	bytes, ok := parseGigabytes(*gigabytes)
	if !ok || *members < 1 || *messages < 1 {
		return seed.Numbers{}, 0, errUsage
	}
	return seed.Numbers{Members: *members, Messages: *messages, Bytes: bytes}, seed.ArchiveWords, nil
}

// parseGigabytes returns the bytes in text, a decimal count of gigabytes,
// e.g. 0.2. It reports false unless they are a whole number above 0.
func parseGigabytes(text string) (int64, bool) {
	// Not a float, which makes 4.1 one byte less.
	gigabytes, ok := new(big.Rat).SetString(text)
	if !ok {
		return 0, false
	}
	bytes := gigabytes.Mul(gigabytes, big.NewRat(1_000_000_000, 1))
	if !bytes.IsInt() || !bytes.Num().IsInt64() || bytes.Sign() <= 0 {
		return 0, false
	}
	return bytes.Num().Int64(), true
}

var errArchiveUnset = errors.New(envArchive + " is required: the path of the archive measure/fetch-enron.sh downloads")

// lockKey names the lock a run holds on its database, so that two never work
// on one stack.
const lockKey = "amplop.seed"

var (
	errRuns     = errors.New("another amplop-seed works on this database: wait for it to end, or stop it")
	errLockLost = errors.New("the lock that keeps other runs of amplop-seed out was lost: run the same command again, and it goes on")
)

// withSeeder calls use with a [seed.Seeder] of the stack the settings name.
// It updates the database first, as amplop start does. It keeps every other
// run away from that stack meanwhile, and returns errRuns if one works there.
func withSeeder(ctx context.Context, use func(ctx context.Context, s *seed.Seeder) error) (err error) {
	database, err := config.Database()
	if err != nil {
		return err
	}
	contentFolder, err := config.ContentFolder()
	if err != nil {
		return err
	}

	// 1. The update, as amplop's own start does: a new stack is filled before
	// amplop first starts, so nothing else has made its tables.
	if err := postgres.Migrate(ctx, database, nil, logging.New(os.Stderr)); err != nil {
		return err
	}

	// 2. The pool: opening it checks that this release may use the database.
	pool, err := postgres.Open(ctx, database, "amplop-seed")
	if err != nil {
		return err
	}
	defer pool.Close()

	// 3. The lock, before the stack's mail is read or made: a second run that
	// looked at the stack before the first one's members were there would give
	// it another password.
	lock, err := postgres.HoldLock(ctx, database, "amplop-seed lock", lockKey)
	if errors.Is(err, postgres.ErrLockHeld) {
		err = errRuns
	}
	if err != nil {
		return err
	}
	defer lock.Release()

	// Without its lock the run ends, since another may begin from now on.
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() {
		select {
		case <-lock.Lost():
			stop(errLockLost)
		case <-ctx.Done():
		}
	}()
	defer func() {
		if err != nil && errors.Is(context.Cause(ctx), errLockLost) {
			err = errLockLost // What the end of ctx broke says nothing more.
		}
	}()

	// 4. The stack.
	settings := seed.Settings{
		ContentFolder: contentFolder,
		Commit:        commit,
		Now:           microtime.Now,
		Progress:      os.Stdout,
	}
	if path := os.Getenv(envArchive); path != "" {
		settings.Archive = seed.Archive(path)
	}
	seeder, err := seed.New(pool, settings)
	if err != nil {
		return err
	}
	err = use(ctx, seeder)
	if errors.Is(err, seed.ErrNoArchive) {
		return errArchiveUnset
	}
	return err
}
