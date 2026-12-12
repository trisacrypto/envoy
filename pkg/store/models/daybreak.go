package models

import (
	"database/sql"
	"time"

	"github.com/google/uuid"
	"go.rtnl.ai/ulid"
)

// DaybreakDirectory is the registered directory of counterparties synced from
// Daybreak; their directory ID is the lowercase Daybreak company UUID.
const DaybreakDirectory = "daybreaks.directory"

// LegacyDaybreakDirectory is the registered directory used by older daybreak:import
// files; it is replaced by DaybreakDirectory.
const LegacyDaybreakDirectory = "daybreak.rotational.io"

// ###########################################################################
// DaybreakSync
// ###########################################################################

// The results of a Daybreak sync that are recorded in the sync state.
const (
	SyncResultSuccess      = "success"      // the changes from Daybreak were applied
	SyncResultNotModified  = "not_modified" // Daybreak has not changed since the last sync
	SyncResultFailed       = "failed"       // the sync failed and will be retried
	SyncResultUnauthorized = "unauthorized" // the license credentials were rejected (401)
	SyncResultForbidden    = "forbidden"    // the license has expired or lacks permissions (403)
)

// DaybreakSync is the state of the Daybreak sync. The cursor is the Last-Modified time
// that Daybreak returned for the last sync that was fully applied, and the other
// fields describe the last sync that was run.
type DaybreakSync struct {
	Cursor   sql.NullTime // the Last-Modified time of the last sync that was fully applied
	Started  sql.NullTime // when the last sync started
	Finished sql.NullTime // when the last sync finished
	Result   string       // one of the SyncResult constants
	Error    string       // the error message if the last sync failed
	Inserted int          // the number of records inserted by the last sync
	Updated  int          // the number of records updated by the last sync
	Deleted  int          // the number of records deleted by the last sync
	Skipped  int          // the number of records skipped by the last sync
	Modified time.Time    // when the sync state was last modified
}

// Scan a complete SELECT into the sync state; the id of the single row is ignored.
func (s *DaybreakSync) Scan(scanner Scanner) error {
	var id int
	return scanner.Scan(
		&id,
		&s.Cursor,
		&s.Started,
		&s.Finished,
		&s.Result,
		&s.Error,
		&s.Inserted,
		&s.Updated,
		&s.Deleted,
		&s.Skipped,
		&s.Modified,
	)
}

// Get the complete named params of the sync state from the model.
func (s *DaybreakSync) Params() []any {
	return []any{
		sql.Named("cursor", s.Cursor),
		sql.Named("started", s.Started),
		sql.Named("finished", s.Finished),
		sql.Named("result", s.Result),
		sql.Named("error", s.Error),
		sql.Named("inserted", s.Inserted),
		sql.Named("updated", s.Updated),
		sql.Named("deleted", s.Deleted),
		sql.Named("skipped", s.Skipped),
		sql.Named("modified", s.Modified),
	}
}

// ###########################################################################
// DaybreakOverride
// ###########################################################################

// The reasons that a user record replaces a Daybreak company.
const (
	OverrideCloned   = "cloned"   // the user cloned the Daybreak counterparty into a user record
	OverrideConflict = "conflict" // a user record already existed for the Daybreak company
)

// DaybreakOverride is a Daybreak company that the sync skips because a user record
// replaces it. Deleting the override allows the company to be synced again.
type DaybreakOverride struct {
	DaybreakID     uuid.UUID // the UUID of the Daybreak company that is skipped
	CounterpartyID ulid.ULID // the user record that replaces the Daybreak company
	Reason         string    // one of the Override constants
	Created        time.Time // when the override was created
	Modified       time.Time // when the override was last modified
}

// Scan a complete SELECT into the override model.
func (o *DaybreakOverride) Scan(scanner Scanner) error {
	return scanner.Scan(
		&o.DaybreakID,
		&o.CounterpartyID,
		&o.Reason,
		&o.Created,
		&o.Modified,
	)
}

// Get the complete named params of the override from the model.
func (o *DaybreakOverride) Params() []any {
	return []any{
		sql.Named("daybreakID", o.DaybreakID),
		sql.Named("counterpartyID", o.CounterpartyID),
		sql.Named("reason", o.Reason),
		sql.Named("created", o.Created),
		sql.Named("modified", o.Modified),
	}
}
