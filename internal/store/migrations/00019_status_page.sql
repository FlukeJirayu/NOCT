-- status_page: the one public page, a single row that always exists. It is off until the admin
-- turns it on. searchable lets search engines list it.
--
-- status_page_entries: the monitors on the page, in the order of position. Visitors see
-- display_name and never the name of the monitor. An entry goes with its monitor.

-- +goose Up
CREATE TABLE status_page (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    enabled     INTEGER NOT NULL,
    title       TEXT    NOT NULL,
    description TEXT    NOT NULL,
    searchable  INTEGER NOT NULL
);
INSERT INTO status_page (id, enabled, title, description, searchable) VALUES (1, 0, '', '', 0);

CREATE TABLE status_page_entries (
    monitor_id   INTEGER PRIMARY KEY REFERENCES monitors (id) ON DELETE CASCADE,
    position     INTEGER NOT NULL,
    display_name TEXT    NOT NULL,
    group_name   TEXT    NOT NULL -- '' is no group
);

-- +goose Down
DROP TABLE status_page_entries;
DROP TABLE status_page;
