package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrNotFound = errors.New("not found")

// ---------- Books ----------

type Book struct {
	Slug         string
	Title        string
	Author       string
	Description  string
	Visibility   string // public | unlisted | private
	Format       string
	S3Prefix     string
	CoverPath    string
	ManifestETag string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (b *Book) IsPublic() bool   { return b.Visibility == "public" }
func (b *Book) IsUnlisted() bool { return b.Visibility == "unlisted" }
func (b *Book) IsPrivate() bool  { return b.Visibility == "private" }

func GetBook(ctx context.Context, db *sql.DB, slug string) (*Book, error) {
	row := db.QueryRowContext(ctx, `SELECT slug,title,author,description,visibility,format,s3_prefix,cover_path,manifest_etag,created_at,updated_at FROM books WHERE slug=?`, slug)
	return scanBook(row)
}

func ListBooks(ctx context.Context, db *sql.DB) ([]*Book, error) {
	rows, err := db.QueryContext(ctx, `SELECT slug,title,author,description,visibility,format,s3_prefix,cover_path,manifest_etag,created_at,updated_at FROM books ORDER BY title COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Book
	for rows.Next() {
		b, err := scanBook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListVisibleBooks returns books visible on the landing page for the given viewer.
// Anonymous viewer: public only. Authenticated non-admin: public + granted-private.
// Admin: public + private. Unlisted is never listed.
func ListVisibleBooks(ctx context.Context, db *sql.DB, userID int64, isAdmin bool) ([]*Book, error) {
	if isAdmin {
		rows, err := db.QueryContext(ctx, `SELECT slug,title,author,description,visibility,format,s3_prefix,cover_path,manifest_etag,created_at,updated_at FROM books WHERE visibility IN ('public','private') ORDER BY title COLLATE NOCASE`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return scanBooks(rows)
	}
	if userID == 0 {
		rows, err := db.QueryContext(ctx, `SELECT slug,title,author,description,visibility,format,s3_prefix,cover_path,manifest_etag,created_at,updated_at FROM books WHERE visibility='public' ORDER BY title COLLATE NOCASE`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return scanBooks(rows)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT b.slug,b.title,b.author,b.description,b.visibility,b.format,b.s3_prefix,b.cover_path,b.manifest_etag,b.created_at,b.updated_at
		FROM books b
		WHERE b.visibility='public'
		   OR (b.visibility='private' AND EXISTS (SELECT 1 FROM book_grants g WHERE g.book_slug=b.slug AND g.user_id=?))
		ORDER BY b.title COLLATE NOCASE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBooks(rows)
}

func CreateBook(ctx context.Context, db *sql.DB, b *Book) error {
	now := time.Now().Unix()
	_, err := db.ExecContext(ctx, `INSERT INTO books(slug,title,author,description,visibility,format,s3_prefix,cover_path,manifest_etag,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		b.Slug, b.Title, b.Author, b.Description, b.Visibility, b.Format, b.S3Prefix, b.CoverPath, b.ManifestETag, now, now)
	return err
}

func UpdateBook(ctx context.Context, db *sql.DB, b *Book) error {
	now := time.Now().Unix()
	res, err := db.ExecContext(ctx, `UPDATE books SET title=?,author=?,description=?,visibility=?,format=?,s3_prefix=?,cover_path=?,manifest_etag=?,updated_at=? WHERE slug=?`,
		b.Title, b.Author, b.Description, b.Visibility, b.Format, b.S3Prefix, b.CoverPath, b.ManifestETag, now, b.Slug)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func SetBookManifestETag(ctx context.Context, db *sql.DB, slug, etag string) error {
	_, err := db.ExecContext(ctx, `UPDATE books SET manifest_etag=?,updated_at=? WHERE slug=?`, etag, time.Now().Unix(), slug)
	return err
}

func DeleteBook(ctx context.Context, db *sql.DB, slug string) error {
	_, err := db.ExecContext(ctx, `DELETE FROM books WHERE slug=?`, slug)
	return err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBook(r rowScanner) (*Book, error) {
	var b Book
	var createdAt, updatedAt int64
	err := r.Scan(&b.Slug, &b.Title, &b.Author, &b.Description, &b.Visibility, &b.Format, &b.S3Prefix, &b.CoverPath, &b.ManifestETag, &createdAt, &updatedAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	b.CreatedAt = time.Unix(createdAt, 0)
	b.UpdatedAt = time.Unix(updatedAt, 0)
	return &b, nil
}

func scanBooks(rows *sql.Rows) ([]*Book, error) {
	var out []*Book
	for rows.Next() {
		b, err := scanBook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ---------- Users ----------

type User struct {
	ID           int64
	OIDCSubject  string
	Username     string
	DisplayName  string
	Email        string
	IsAdmin      bool
	CreatedAt    time.Time
	LastSeenAt   time.Time
}

const userCols = `id,oidc_subject,username,display_name,email,is_admin,created_at,last_seen_at`

func GetUser(ctx context.Context, db *sql.DB, id int64) (*User, error) {
	row := db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id=?`, id)
	return scanUser(row)
}

func GetUserBySubject(ctx context.Context, db *sql.DB, subject string) (*User, error) {
	row := db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE oidc_subject=?`, subject)
	return scanUser(row)
}

func GetUserByUsername(ctx context.Context, db *sql.DB, username string) (*User, error) {
	row := db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username=?`, username)
	return scanUser(row)
}

func ListUsers(ctx context.Context, db *sql.DB) ([]*User, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY username COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UpsertOIDCUser creates the user if oidc_subject is unseen, otherwise updates the mutable
// claim-derived fields (username, display_name, email). Returns the resolved user with id.
func UpsertOIDCUser(ctx context.Context, db *sql.DB, subject, username, displayName, email string, isAdmin bool) (*User, error) {
	now := time.Now().Unix()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Resolve a non-conflicting username if someone else has it.
	finalUsername, err := uniqueUsername(ctx, tx, subject, username)
	if err != nil {
		return nil, err
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO users(oidc_subject,username,display_name,email,is_admin,created_at,last_seen_at)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(oidc_subject) DO UPDATE SET
			username=excluded.username,
			display_name=excluded.display_name,
			email=excluded.email,
			is_admin=excluded.is_admin,
			last_seen_at=excluded.last_seen_at
	`, subject, finalUsername, displayName, email, boolInt(isAdmin), now, now)
	if err != nil {
		return nil, err
	}
	_ = res
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return GetUserBySubject(ctx, db, subject)
}

// uniqueUsername returns the requested username if free (or already ours), otherwise appends
// a short suffix until it's unique. Operates within the calling transaction.
func uniqueUsername(ctx context.Context, tx *sql.Tx, subject, want string) (string, error) {
	candidate := want
	for i := 0; i < 20; i++ {
		var existingSubject string
		err := tx.QueryRowContext(ctx, `SELECT oidc_subject FROM users WHERE username=?`, candidate).Scan(&existingSubject)
		if err == sql.ErrNoRows {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		if existingSubject == subject {
			return candidate, nil
		}
		candidate = want + "-" + randSuffix(4)
	}
	return "", errors.New("could not allocate unique username")
}

func randSuffix(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[time.Now().UnixNano()%int64(len(alphabet))]
		time.Sleep(time.Nanosecond) // ensure UnixNano changes
	}
	return string(b)
}

func SetUserAdmin(ctx context.Context, db *sql.DB, id int64, isAdmin bool) error {
	_, err := db.ExecContext(ctx, `UPDATE users SET is_admin=? WHERE id=?`, boolInt(isAdmin), id)
	return err
}

func TouchUserLastSeen(ctx context.Context, db *sql.DB, id int64) error {
	_, err := db.ExecContext(ctx, `UPDATE users SET last_seen_at=? WHERE id=?`, time.Now().Unix(), id)
	return err
}

func scanUser(r rowScanner) (*User, error) {
	var u User
	var createdAt, lastSeenAt int64
	var isAdmin int
	err := r.Scan(&u.ID, &u.OIDCSubject, &u.Username, &u.DisplayName, &u.Email, &isAdmin, &createdAt, &lastSeenAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.IsAdmin = isAdmin != 0
	u.CreatedAt = time.Unix(createdAt, 0)
	u.LastSeenAt = time.Unix(lastSeenAt, 0)
	return &u, nil
}

// ---------- OIDC states (CSRF + PKCE) ----------

type OIDCState struct {
	State        string
	CodeVerifier string
	RedirectTo   string
	ExpiresAt    time.Time
}

func CreateOIDCState(ctx context.Context, db *sql.DB, s *OIDCState) error {
	_, err := db.ExecContext(ctx, `INSERT INTO oidc_states(state,code_verifier,redirect_to,expires_at,created_at) VALUES (?,?,?,?,?)`,
		s.State, s.CodeVerifier, s.RedirectTo, s.ExpiresAt.Unix(), time.Now().Unix())
	return err
}

// ConsumeOIDCState deletes and returns the row in one transaction. Returns ErrNotFound if missing or expired.
func ConsumeOIDCState(ctx context.Context, db *sql.DB, state string) (*OIDCState, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	row := tx.QueryRowContext(ctx, `SELECT state,code_verifier,redirect_to,expires_at FROM oidc_states WHERE state=?`, state)
	var s OIDCState
	var exp int64
	if err := row.Scan(&s.State, &s.CodeVerifier, &s.RedirectTo, &exp); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.ExpiresAt = time.Unix(exp, 0)
	if _, err := tx.ExecContext(ctx, `DELETE FROM oidc_states WHERE state=?`, state); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if time.Now().After(s.ExpiresAt) {
		return nil, ErrNotFound
	}
	return &s, nil
}

func DeleteExpiredOIDCStates(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `DELETE FROM oidc_states WHERE expires_at < ?`, time.Now().Unix())
	return err
}

// ---------- Sessions ----------

type Session struct {
	ID         string
	UserID     int64
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
	UserAgent  string
}

func CreateSession(ctx context.Context, db *sql.DB, s *Session) error {
	_, err := db.ExecContext(ctx, `INSERT INTO sessions(id,user_id,created_at,expires_at,last_seen_at,user_agent) VALUES (?,?,?,?,?,?)`,
		s.ID, s.UserID, s.CreatedAt.Unix(), s.ExpiresAt.Unix(), s.LastSeenAt.Unix(), s.UserAgent)
	return err
}

func GetSession(ctx context.Context, db *sql.DB, id string) (*Session, error) {
	row := db.QueryRowContext(ctx, `SELECT id,user_id,created_at,expires_at,last_seen_at,user_agent FROM sessions WHERE id=?`, id)
	var s Session
	var c, e, l int64
	if err := row.Scan(&s.ID, &s.UserID, &c, &e, &l, &s.UserAgent); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.CreatedAt = time.Unix(c, 0)
	s.ExpiresAt = time.Unix(e, 0)
	s.LastSeenAt = time.Unix(l, 0)
	return &s, nil
}

func TouchSession(ctx context.Context, db *sql.DB, id string, newExpires time.Time) error {
	_, err := db.ExecContext(ctx, `UPDATE sessions SET last_seen_at=?,expires_at=? WHERE id=?`, time.Now().Unix(), newExpires.Unix(), id)
	return err
}

func DeleteSession(ctx context.Context, db *sql.DB, id string) error {
	_, err := db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, id)
	return err
}

func DeleteExpiredSessions(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, time.Now().Unix())
	return err
}

// ---------- Book grants ----------

func ListBookGrants(ctx context.Context, db *sql.DB, slug string) ([]*User, error) {
	rows, err := db.QueryContext(ctx, `SELECT u.id,u.oidc_subject,u.username,u.display_name,u.email,u.is_admin,u.created_at,u.last_seen_at FROM book_grants g JOIN users u ON u.id=g.user_id WHERE g.book_slug=? ORDER BY u.username COLLATE NOCASE`, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func HasBookGrant(ctx context.Context, db *sql.DB, slug string, userID int64) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM book_grants WHERE book_slug=? AND user_id=?`, slug, userID).Scan(&n)
	return n > 0, err
}

func GrantBook(ctx context.Context, db *sql.DB, slug string, userID, grantedBy int64) error {
	_, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO book_grants(book_slug,user_id,granted_by,created_at) VALUES (?,?,?,?)`,
		slug, userID, grantedBy, time.Now().Unix())
	return err
}

func RevokeBook(ctx context.Context, db *sql.DB, slug string, userID int64) error {
	_, err := db.ExecContext(ctx, `DELETE FROM book_grants WHERE book_slug=? AND user_id=?`, slug, userID)
	return err
}

// ---------- Share tokens ----------

type ShareToken struct {
	Token     string
	BookSlug  string
	Label     string
	ExpiresAt time.Time
	MaxUses   int
	UseCount  int
	CreatedBy sql.NullInt64
	CreatedAt time.Time
}

func (t *ShareToken) Expired() bool {
	return !t.ExpiresAt.IsZero() && time.Now().After(t.ExpiresAt)
}
func (t *ShareToken) Exhausted() bool {
	return t.MaxUses > 0 && t.UseCount >= t.MaxUses
}

func CreateShareToken(ctx context.Context, db *sql.DB, t *ShareToken) error {
	exp := int64(0)
	if !t.ExpiresAt.IsZero() {
		exp = t.ExpiresAt.Unix()
	}
	_, err := db.ExecContext(ctx, `INSERT INTO share_tokens(token,book_slug,label,expires_at,max_uses,use_count,created_by,created_at) VALUES (?,?,?,?,?,0,?,?)`,
		t.Token, t.BookSlug, t.Label, exp, t.MaxUses, t.CreatedBy, time.Now().Unix())
	return err
}

func GetShareToken(ctx context.Context, db *sql.DB, token string) (*ShareToken, error) {
	row := db.QueryRowContext(ctx, `SELECT token,book_slug,label,expires_at,max_uses,use_count,created_by,created_at FROM share_tokens WHERE token=?`, token)
	return scanShareToken(row)
}

func ListShareTokens(ctx context.Context, db *sql.DB, slug string) ([]*ShareToken, error) {
	rows, err := db.QueryContext(ctx, `SELECT token,book_slug,label,expires_at,max_uses,use_count,created_by,created_at FROM share_tokens WHERE book_slug=? ORDER BY created_at DESC`, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ShareToken
	for rows.Next() {
		t, err := scanShareToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func IncrementShareTokenUse(ctx context.Context, db *sql.DB, token string) error {
	// Atomic increment subject to max_uses (if set).
	res, err := db.ExecContext(ctx, `UPDATE share_tokens SET use_count=use_count+1 WHERE token=? AND (max_uses=0 OR use_count<max_uses)`, token)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func DeleteShareToken(ctx context.Context, db *sql.DB, token string) error {
	_, err := db.ExecContext(ctx, `DELETE FROM share_tokens WHERE token=?`, token)
	return err
}

func scanShareToken(r rowScanner) (*ShareToken, error) {
	var t ShareToken
	var exp, createdAt int64
	if err := r.Scan(&t.Token, &t.BookSlug, &t.Label, &exp, &t.MaxUses, &t.UseCount, &t.CreatedBy, &createdAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if exp != 0 {
		t.ExpiresAt = time.Unix(exp, 0)
	}
	t.CreatedAt = time.Unix(createdAt, 0)
	return &t, nil
}

// ---------- Bookmarks ----------

type Bookmark struct {
	UserID    int64
	BookSlug  string
	ChapterID string
	Fragment  string
	Label     string
	CreatedAt time.Time
}

func (b *Bookmark) ID() string {
	// Synthetic id: "<chapter>:<fragment>" — uniqueness matches PK.
	return b.ChapterID + ":" + b.Fragment
}

func ListBookmarks(ctx context.Context, db *sql.DB, userID int64, slug string) ([]*Bookmark, error) {
	rows, err := db.QueryContext(ctx, `SELECT user_id,book_slug,chapter_id,fragment,label,created_at FROM bookmarks WHERE user_id=? AND book_slug=? ORDER BY created_at`, userID, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Bookmark
	for rows.Next() {
		var b Bookmark
		var created int64
		if err := rows.Scan(&b.UserID, &b.BookSlug, &b.ChapterID, &b.Fragment, &b.Label, &created); err != nil {
			return nil, err
		}
		b.CreatedAt = time.Unix(created, 0)
		out = append(out, &b)
	}
	return out, rows.Err()
}

func UpsertBookmark(ctx context.Context, db *sql.DB, b *Bookmark) error {
	_, err := db.ExecContext(ctx, `INSERT INTO bookmarks(user_id,book_slug,chapter_id,fragment,label,created_at) VALUES (?,?,?,?,?,?) ON CONFLICT(user_id,book_slug,chapter_id,fragment) DO UPDATE SET label=excluded.label`,
		b.UserID, b.BookSlug, b.ChapterID, b.Fragment, b.Label, time.Now().Unix())
	return err
}

func DeleteBookmark(ctx context.Context, db *sql.DB, userID int64, slug, chapterID, fragment string) error {
	_, err := db.ExecContext(ctx, `DELETE FROM bookmarks WHERE user_id=? AND book_slug=? AND chapter_id=? AND fragment=?`, userID, slug, chapterID, fragment)
	return err
}

// ---------- Progress ----------

type Progress struct {
	UserID    int64
	BookSlug  string
	ChapterID string
	ScrollPct float64
	UpdatedAt time.Time
}

func GetProgress(ctx context.Context, db *sql.DB, userID int64, slug string) (*Progress, error) {
	row := db.QueryRowContext(ctx, `SELECT user_id,book_slug,chapter_id,scroll_pct,updated_at FROM progress WHERE user_id=? AND book_slug=?`, userID, slug)
	var p Progress
	var updated int64
	if err := row.Scan(&p.UserID, &p.BookSlug, &p.ChapterID, &p.ScrollPct, &updated); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.UpdatedAt = time.Unix(updated, 0)
	return &p, nil
}

func UpsertProgress(ctx context.Context, db *sql.DB, p *Progress) error {
	_, err := db.ExecContext(ctx, `INSERT INTO progress(user_id,book_slug,chapter_id,scroll_pct,updated_at) VALUES (?,?,?,?,?) ON CONFLICT(user_id,book_slug) DO UPDATE SET chapter_id=excluded.chapter_id,scroll_pct=excluded.scroll_pct,updated_at=excluded.updated_at`,
		p.UserID, p.BookSlug, p.ChapterID, p.ScrollPct, time.Now().Unix())
	return err
}

// ---------- Render errors ----------

func RecordRenderError(ctx context.Context, db *sql.DB, slug, chapterID, msg string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO render_errors(book_slug,chapter_id,occurred_at,message) VALUES (?,?,?,?)`,
		slug, chapterID, time.Now().Unix(), msg)
	return err
}

type RenderError struct {
	ID         int64
	BookSlug   string
	ChapterID  string
	OccurredAt time.Time
	Message    string
}

func ListRecentRenderErrors(ctx context.Context, db *sql.DB, limit int) ([]*RenderError, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,book_slug,chapter_id,occurred_at,message FROM render_errors ORDER BY occurred_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*RenderError
	for rows.Next() {
		var r RenderError
		var ts int64
		if err := rows.Scan(&r.ID, &r.BookSlug, &r.ChapterID, &ts, &r.Message); err != nil {
			return nil, err
		}
		r.OccurredAt = time.Unix(ts, 0)
		out = append(out, &r)
	}
	return out, rows.Err()
}

// ---------- helpers ----------

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// IsUniqueViolation reports whether err is a SQLite UNIQUE constraint failure.
func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}
