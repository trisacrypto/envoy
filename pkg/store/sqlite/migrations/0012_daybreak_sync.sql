-- Adds the fields and tables used to sync the Daybreak counterparty dataset into Envoy.
--
-- Daybreak companies are synced into counterparties with source='daybreak'; they are
-- identified by registered_directory='daybreaks.directory' and a directory_id that is
-- the lowercase Daybreak company UUID. Daybreak counterparties are read-only and are
-- only modified by the sync. Daybreak contacts are synced into contacts and store the
-- Daybreak contact UUID so that the sync can update and delete them.
BEGIN;

-- Records created by the daybreak:import command used the old Daybreak domain as the
-- registered directory. If more than one counterparty has the same Daybreak company
-- UUID then the oldest is kept as the Daybreak record and the newer copies are
-- converted into user records so that the unique index below cannot fail.
UPDATE counterparties SET source='user', directory_id=NULL, registered_directory=NULL
WHERE source='daybreak'
    AND id<>(
        SELECT MIN(c.id) FROM counterparties c
        WHERE c.source='daybreak' AND LOWER(c.directory_id)=LOWER(counterparties.directory_id)
    );

UPDATE counterparties SET registered_directory='daybreaks.directory', directory_id=LOWER(directory_id)
WHERE source='daybreak';

-- A Daybreak company can only be synced into a single counterparty.
CREATE UNIQUE INDEX IF NOT EXISTS counterparties_daybreak_unique
    ON counterparties(registered_directory, directory_id) WHERE source='daybreak';

-- Daybreak does not report primary contacts yet, but the primary contact (or the first
-- contact) is used as the sunrise endpoint of a Daybreak counterparty. The Daybreak ID
-- is the UUID of the Daybreak contact that the contact is synced from; the contacts
-- of the imported counterparties are linked by email address during the first sync.
ALTER TABLE contacts ADD COLUMN is_primary BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE contacts ADD COLUMN daybreak_id TEXT DEFAULT NULL;

-- The Daybreak ID can be either NULL or a unique UUID.
CREATE UNIQUE INDEX IF NOT EXISTS contacts_daybreak_id_unique ON contacts(daybreak_id);

-- The state of the Daybreak sync, which only ever has a single row. The cursor is the
-- Last-Modified time that Daybreak returned for the last sync that was fully applied;
-- it is only updated in the same transaction as the changes from the sync. The other
-- fields record the result of the last sync to display to users.
CREATE TABLE IF NOT EXISTS daybreak_sync (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    cursor      DATETIME DEFAULT NULL,
    started     DATETIME DEFAULT NULL,
    finished    DATETIME DEFAULT NULL,
    result      TEXT NOT NULL DEFAULT '',
    error       TEXT NOT NULL DEFAULT '',
    inserted    INTEGER NOT NULL DEFAULT 0,
    updated     INTEGER NOT NULL DEFAULT 0,
    deleted     INTEGER NOT NULL DEFAULT 0,
    skipped     INTEGER NOT NULL DEFAULT 0,
    modified    DATETIME NOT NULL
);

-- Daybreak companies that the sync skips because a user record replaces them; either
-- because the user cloned the Daybreak counterparty (which converts it into a user
-- record in place) or because a user record already existed for the company when it
-- was synced. Deleting the override (or the user record) allows the company to be
-- synced again.
CREATE TABLE IF NOT EXISTS daybreak_overrides (
    daybreak_id     TEXT PRIMARY KEY,
    counterparty_id TEXT NOT NULL,
    reason          TEXT NOT NULL,
    created         DATETIME NOT NULL,
    modified        DATETIME NOT NULL,
    FOREIGN KEY (counterparty_id) REFERENCES counterparties(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS daybreak_overrides_counterparty_id ON daybreak_overrides(counterparty_id);

COMMIT;
