-- domains: what the registry said about each registrable domain that an http monitor with
-- domainExpiryAlert uses. One row per domain, however many monitors use it. The option itself is
-- in monitors.config: a monitor from before it has no such key, which means off.
--
-- Only a lookup that worked writes expires_at and registrar, so an error keeps the last known
-- ones. error is written by Noct, never the text of a reply. alerted_days is the smallest mark
-- (30, 14, 7, 1, or 0 for expired) alerted for this expiry date; NULL is none.

-- +goose Up
CREATE TABLE domains (
    name          TEXT    PRIMARY KEY, -- lower case, punycode
    state         TEXT    NOT NULL CHECK (state IN ('ok', 'no_rdap', 'not_found', 'error')),
    error         TEXT,
    expires_at    INTEGER,
    registrar     TEXT,
    checked_at    INTEGER NOT NULL,
    next_check_at INTEGER NOT NULL,
    failures      INTEGER NOT NULL, -- in a row
    alerted_days  INTEGER
) WITHOUT ROWID;

-- +goose Down
DROP TABLE domains;
