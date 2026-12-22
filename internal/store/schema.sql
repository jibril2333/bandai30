CREATE TABLE IF NOT EXISTS items (
    id           TEXT PRIMARY KEY,
    series       TEXT NOT NULL,
    category     TEXT NOT NULL DEFAULT '',
    name         TEXT NOT NULL,
    name_zh      TEXT NOT NULL DEFAULT '',
    release_date TEXT NOT NULL DEFAULT '',
    price        TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'none',
    notes        TEXT NOT NULL DEFAULT '',
    photo_url    TEXT NOT NULL DEFAULT '',
    -- The work a kit comes from (エヴァンゲリオン, デジモンシリーズ, …), as Bandai
    -- files it under /series/. A separate axis from `series`, which holds the
    -- product line: RG 初号機 is a GUNPLA kit AND an Evangelion one, and a
    -- collection cannot express both.
    franchise    TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_items_series       ON items(series);
-- idx_items_franchise is created in migrate(), not here: this file runs first
-- and CREATE TABLE IF NOT EXISTS is a no-op on an existing database, so the
-- column does not exist yet and indexing it fails the whole schema step.
CREATE INDEX IF NOT EXISTS idx_items_status       ON items(status);
CREATE INDEX IF NOT EXISTS idx_items_release_date ON items(release_date);

CREATE TABLE IF NOT EXISTS collections (
    code        TEXT PRIMARY KEY,   -- matches items.series (e.g. "30MS", "METAL BUILD")
    slug        TEXT NOT NULL,      -- URL route segment (e.g. "30ms", "metalbuild")
    name        TEXT NOT NULL,      -- display name
    family      TEXT NOT NULL DEFAULT '', -- grouping on landing/nav (e.g. "30 Minutes")
    tagline     TEXT NOT NULL DEFAULT '',
    color       TEXT NOT NULL DEFAULT '#e8467a',
    scraper     TEXT NOT NULL DEFAULT '',  -- "bandai-hobby" | "tamashii" | "" (manual)
    scraper_arg TEXT NOT NULL DEFAULT '',  -- brand slug for the scraper
    type        TEXT NOT NULL DEFAULT 'kit', -- "kit" (assemble) | "finished" (pre-built toy)
    sort_order  INTEGER NOT NULL DEFAULT 0,
    -- When the first complete import of these listings finished; 0 until then.
    -- Items that arrived in that import are the back catalogue, not new
    -- products, whatever their created_at says. See NewSince.
    imported_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_collections_slug ON collections(slug);

CREATE TABLE IF NOT EXISTS users (
    username      TEXT PRIMARY KEY,
    password_hash TEXT NOT NULL,
    created_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
    token      TEXT PRIMARY KEY,
    username   TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    FOREIGN KEY(username) REFERENCES users(username) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);

-- Gallery shots from an item's detail page. items.photo_url stays the cover
-- image, so everything that only needs one picture is unaffected.
CREATE TABLE IF NOT EXISTS item_photos (
    item_id TEXT NOT NULL,
    idx     INTEGER NOT NULL,   -- display order within the gallery
    url     TEXT NOT NULL,      -- local path, e.g. /photos/01_5027_2.jpg
    src     TEXT NOT NULL DEFAULT '', -- remote URL it came from, minus signature
    PRIMARY KEY (item_id, idx),
    FOREIGN KEY (item_id) REFERENCES items(id) ON DELETE CASCADE
);

-- Photos the owner took, kept in a separate table from item_photos on purpose:
-- a scrape replaces an item's whole gallery, so anything of theirs stored
-- there would be wiped on the next refresh. These are irreplaceable.
CREATE TABLE IF NOT EXISTS user_photos (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    item_id  TEXT NOT NULL,
    url      TEXT NOT NULL,      -- local path under /photos/
    caption  TEXT NOT NULL DEFAULT '',
    added_at INTEGER NOT NULL,
    FOREIGN KEY (item_id) REFERENCES items(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_user_photos_item ON user_photos(item_id, id);

-- Small key/value bag for scheduler bookkeeping that must outlive the process
-- (e.g. last_scrape_at — see the weekly refresh in cmd/bandai30).
CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_log (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    ts        INTEGER NOT NULL,
    username  TEXT,
    action    TEXT NOT NULL,
    item_id   TEXT,
    detail    TEXT
);
CREATE INDEX IF NOT EXISTS idx_audit_item ON audit_log(item_id);
CREATE INDEX IF NOT EXISTS idx_audit_ts   ON audit_log(ts);
