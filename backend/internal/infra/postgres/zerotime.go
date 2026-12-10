package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// errZeroTime is the error for a zero [time.Time] given for a timestamptz
// value.
var errZeroTime = errors.New("zero time for timestamptz: set the time (only a column that may be empty takes a nil *time.Time)")

// refuseZeroTime makes conn refuse a zero time given for a timestamptz
// value, alone or inside an array or range, in every query mode, batch,
// and copy. A set time, a nil pointer, NULL, and infinity pass. Reading
// is unchanged.
//
// DESIGN: Go's zero time is 1 January of year 1, which PostgreSQL stores
// as a real time, so a statement that forgets its time would save year 1
// unnoticed; NOT NULL does not catch it. It also runs on the pools DBOS
// is given ([OpenDBOS]). The guard does not reach:
//   - The connection dbosutil's Client.Tx opens on its own to save a
//     workflow: it runs no pool hook, so it also lacks the
//     idle_in_transaction_session_timeout [OpenDBOS] sets.
//   - The migrations, and SQL a test writes on a connection of its own.
//   - A wrong time that is not the zero value, e.g. time.Unix(0, 0).
//   - A time that is not a timestamptz argument, e.g. one inside a job's
//     input, which DBOS stores as text.
//   - timestamp without time zone and date, which amplop has no column of.
//   - A zero [pgtype.Timestamp] or [pgtype.Date] given for a timestamptz
//     value where the parameter types are unknown ([pgx.QueryExecModeExec],
//     the simple protocol).
//
// [errors.Is] does not find [errZeroTime] through [pgx.Conn.CopyFrom]: the
// copy is refused, but its error carries only the message.
func refuseZeroTime(_ context.Context, conn *pgx.Conn) error {
	typeMap := conn.TypeMap()
	timestamptz, ok := typeMap.TypeForOID(pgtype.TimestamptzOID)
	if !ok {
		return errors.New("pgx has no timestamptz type")
	}

	typeMap.RegisterType(&pgtype.Type{Name: timestamptz.Name, OID: timestamptz.OID, Codec: zeroTimeCodec{Codec: timestamptz.Codec}})

	// NOTE: Where a query's parameter types are unknown (QueryExecModeExec
	// and the simple protocol, e.g. set in the database URL for PgBouncer),
	// pgx picks a type by the Go value from a built-in list the line above
	// does not replace (pgx v5.13.0, undocumented). A time.Time still ends
	// at the codec above; pgx's own Timestamptz does not, as a value or as
	// a pointer, so both are named here. TestZeroTime checks every form in
	// those modes.
	typeMap.RegisterDefaultPgType(pgtype.Timestamptz{}, timestamptz.Name)
	typeMap.RegisterDefaultPgType(&pgtype.Timestamptz{}, timestamptz.Name)
	return nil
}

// zeroTimeCodec is pgx's timestamptz codec with encode plans that refuse
// a zero time.
type zeroTimeCodec struct{ pgtype.Codec }

// PlanEncode returns pgx's plan for value wrapped by [zeroTimePlan], or
// nil when pgx has none.
func (c zeroTimeCodec) PlanEncode(m *pgtype.Map, oid uint32, format int16, value any) pgtype.EncodePlan {
	plan := c.Codec.PlanEncode(m, oid, format, value)
	if plan == nil {
		return nil
	}
	return zeroTimePlan{next: plan}
}

// zeroTimePlan refuses a zero time and hands every other value to next.
type zeroTimePlan struct{ next pgtype.EncodePlan }

// Encode returns [errZeroTime] for a set, finite zero time, and next's
// encoding otherwise.
func (p zeroTimePlan) Encode(value any, buf []byte) ([]byte, error) {
	// NOTE: pgx documents no limit on the Go types that reach this codec.
	// One it reads no timestamptz from passes unguarded, not panics.
	valuer, ok := value.(pgtype.TimestamptzValuer)
	if !ok {
		return p.next.Encode(value, buf)
	}

	timestamp, err := valuer.TimestamptzValue()
	if err == nil && timestamp.Valid && timestamp.InfinityModifier == pgtype.Finite && timestamp.Time.IsZero() {
		return nil, errZeroTime
	}
	return p.next.Encode(value, buf)
}
