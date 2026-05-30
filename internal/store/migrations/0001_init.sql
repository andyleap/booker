-- Books are registered through the admin UI; content lives in S3.
CREATE TABLE books (
    slug           TEXT PRIMARY KEY,
    title          TEXT NOT NULL DEFAULT '',
    author         TEXT NOT NULL DEFAULT '',
    description    TEXT NOT NULL DEFAULT '',
    visibility     TEXT NOT NULL CHECK (visibility IN ('public','unlisted','private')),
    format         TEXT NOT NULL DEFAULT 'markdown',
    s3_prefix      TEXT NOT NULL,
    cover_path     TEXT NOT NULL DEFAULT '',
    manifest_etag  TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);

-- Users are upserted on OIDC login. oidc_subject is the immutable identifier (sub claim).
CREATE TABLE users (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    oidc_subject   TEXT NOT NULL UNIQUE,
    username       TEXT NOT NULL UNIQUE,
    display_name   TEXT NOT NULL DEFAULT '',
    email          TEXT NOT NULL DEFAULT '',
    is_admin       INTEGER NOT NULL DEFAULT 0,
    created_at     INTEGER NOT NULL,
    last_seen_at   INTEGER NOT NULL DEFAULT 0
);

-- Short-lived state for the OIDC redirect (state + PKCE verifier + post-login redirect).
CREATE TABLE oidc_states (
    state          TEXT PRIMARY KEY,
    code_verifier  TEXT NOT NULL,
    redirect_to    TEXT NOT NULL DEFAULT '/',
    expires_at     INTEGER NOT NULL,
    created_at     INTEGER NOT NULL
);

CREATE TABLE sessions (
    id            TEXT PRIMARY KEY,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at    INTEGER NOT NULL,
    expires_at    INTEGER NOT NULL,
    last_seen_at  INTEGER NOT NULL,
    user_agent    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_sessions_user ON sessions(user_id);
CREATE INDEX idx_sessions_expires ON sessions(expires_at);

CREATE TABLE book_grants (
    book_slug   TEXT NOT NULL REFERENCES books(slug) ON DELETE CASCADE,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    granted_by  INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (book_slug, user_id)
);
CREATE INDEX idx_book_grants_user ON book_grants(user_id);

CREATE TABLE share_tokens (
    token       TEXT PRIMARY KEY,
    book_slug   TEXT NOT NULL REFERENCES books(slug) ON DELETE CASCADE,
    label       TEXT NOT NULL DEFAULT '',
    expires_at  INTEGER NOT NULL DEFAULT 0,
    max_uses    INTEGER NOT NULL DEFAULT 0,
    use_count   INTEGER NOT NULL DEFAULT 0,
    created_by  INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at  INTEGER NOT NULL
);
CREATE INDEX idx_share_tokens_book ON share_tokens(book_slug);

CREATE TABLE bookmarks (
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_slug   TEXT NOT NULL REFERENCES books(slug) ON DELETE CASCADE,
    chapter_id  TEXT NOT NULL,
    fragment    TEXT NOT NULL DEFAULT '',
    label       TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (user_id, book_slug, chapter_id, fragment)
);

CREATE TABLE progress (
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_slug   TEXT NOT NULL REFERENCES books(slug) ON DELETE CASCADE,
    chapter_id  TEXT NOT NULL,
    scroll_pct  REAL NOT NULL DEFAULT 0,
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (user_id, book_slug)
);

CREATE TABLE render_errors (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    book_slug    TEXT NOT NULL,
    chapter_id   TEXT NOT NULL DEFAULT '',
    occurred_at  INTEGER NOT NULL,
    message      TEXT NOT NULL
);
CREATE INDEX idx_render_errors_book_time ON render_errors(book_slug, occurred_at);
