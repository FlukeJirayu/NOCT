-- domains: what the registry said about each registrable domain that an http monitor with
-- domainExpiryAlert uses. One row per domain, however many monitors use it. The option itself is
-- in monitors.config: a monitor from before it has no such key, which means off.
--
-- Only a lookup that gave a date writes expires_at, registrar and found_at, so any other result
-- keeps the last known ones. error is written by Noct, never the text of a reply. alerted_days is
-- the smallest mark (30, 14, 7, 1, or 0 for expired) alerted for this expiry date; NULL is none.
-- missing_alerted is 1 once the alert that the registry no longer knows the domain is queued,
-- until the registry knows it again.

-- +goose Up
CREATE TABLE domains (
    name            TEXT    PRIMARY KEY, -- lower case, punycode
    state           TEXT    NOT NULL CHECK (state IN ('ok', 'no_rdap', 'not_found', 'error')),
    error           TEXT,
    expires_at      INTEGER,
    registrar       TEXT,
    found_at        INTEGER,
    checked_at      INTEGER NOT NULL,
    next_check_at   INTEGER NOT NULL,
    failures        INTEGER NOT NULL, -- in a row
    alerted_days    INTEGER,
    missing_alerted INTEGER NOT NULL
) WITHOUT ROWID;

-- +goose Down
DROP TABLE domains;
