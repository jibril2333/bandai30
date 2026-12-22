package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// LocalUser owns whatever is recorded while the app runs without login. The
// first administrator takes those records over; see AdoptLocal.
const LocalUser = "anon"

// Item is one product in the catalogue, together with what one account has
// recorded about it. Status, NameZh and Notes are that account's; PhotoURL is
// theirs when they chose a cover, and the catalogue's otherwise. Read without
// an account, they are "none" and empty.
type Item struct {
	ID          string `json:"id"`
	Series      string `json:"series"`
	Category    string `json:"category"`
	Name        string `json:"name"`
	NameZh      string `json:"nameZh"`
	ReleaseDate string `json:"releaseDate"`
	Price       string `json:"price"`
	Status      string `json:"status"`
	Notes       string `json:"notes"`
	PhotoURL    string `json:"photoUrl"`
	Franchise   string `json:"franchise"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// ItemFilter narrows ListItems results.
type ItemFilter struct {
	User      string // whose marks to attach; "" = the bare catalogue
	Series    string
	Category  string
	Franchise string
	Status    string
	Marked    bool   // only items the user has marked (status != 'none')
	Search    string // matches name / nameZh / notes (case-insensitive)
	// Since, if not nil, keeps the items added to their collection after the
	// time given for it, and none of a collection it leaves out. See NewSince.
	Since  map[string]int64
	Limit  int
	Offset int
}

type Store struct {
	DB  *sql.DB
	dir string // where the database file lives
}

// Open opens (or creates) the SQLite database at path and applies the schema.
func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite serialises writes; WAL handles concurrent readers via separate handle if needed
	if _, err := db.ExecContext(context.Background(), schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	s := &Store{DB: db, dir: filepath.Dir(path)}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// migrate applies idempotent schema tweaks for databases created by older versions.
func (s *Store) migrate(ctx context.Context) error {
	// item_photos.src records where each shot came from; without it a
	// reordered source list leaves stale files in place.
	if !s.columnExists(ctx, "item_photos", "src") {
		if _, err := s.DB.ExecContext(ctx, `ALTER TABLE item_photos ADD COLUMN src TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// items.franchise records the work a kit is from, which the product-line
	// listings do not carry.
	if !s.columnExists(ctx, "items", "franchise") {
		if _, err := s.DB.ExecContext(ctx, `ALTER TABLE items ADD COLUMN franchise TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// Indexed here rather than in schema.sql, which runs before this and
	// cannot see a column it has not added yet on an existing database.
	if _, err := s.DB.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_items_franchise ON items(franchise)`); err != nil {
		return err
	}
	// collections.imported_at separates the back catalogue from later arrivals.
	// A collection that already holds items has had its first import, so it is
	// marked done with a timestamp older than any item; one still at 0 would
	// treat its next refresh as a first import and hide real arrivals.
	if !s.columnExists(ctx, "collections", "imported_at") {
		if _, err := s.DB.ExecContext(ctx, `ALTER TABLE collections ADD COLUMN imported_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(ctx,
			`UPDATE collections SET imported_at=1 WHERE code IN (SELECT DISTINCT series FROM items)`); err != nil {
			return err
		}
	}
	// collections.type was added after the initial release.
	if !s.columnExists(ctx, "collections", "type") {
		if _, err := s.DB.ExecContext(ctx, `ALTER TABLE collections ADD COLUMN type TEXT NOT NULL DEFAULT 'kit'`); err != nil {
			return err
		}
	}
	// Accounts that predate the distinction could do everything.
	if !s.columnExists(ctx, "users", "is_admin") {
		if _, err := s.DB.ExecContext(ctx, `ALTER TABLE users ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE users SET is_admin=1`); err != nil {
			return err
		}
	}
	if s.columnExists(ctx, "items", "status") {
		if err := s.splitUserFields(ctx); err != nil {
			return fmt.Errorf("move marks to user_items: %w", err)
		}
	}
	if _, err := s.DB.ExecContext(ctx, `DROP INDEX IF EXISTS idx_user_photos_item`); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_user_photos_owner ON user_photos(username, item_id, id)`)
	return err
}

// splitUserFields moves what the owner recorded out of the catalogue table and
// into user_items, under LocalUser, then drops the old columns.
//
// The columns go rather than linger: a leftover items.status would still be in
// every backup and every careless SELECT *, holding one person's collection in
// a table that is now read by everyone. They exist nowhere else, so a verified
// snapshot is taken first and the row counts are compared before anything is
// dropped. All of it is one transaction.
func (s *Store) splitUserFields(ctx context.Context) error {
	if n, err := s.ItemCount(ctx); err != nil {
		return err
	} else if n > 0 {
		if _, err := s.Backup(ctx, filepath.Join(s.dir, "backups")); err != nil {
			return fmt.Errorf("snapshot before migrating: %w", err)
		}
	}
	// Looked up before the transaction: there is a single connection, and a
	// query outside the transaction would wait for it forever.
	photosHaveOwner := s.columnExists(ctx, "user_photos", "username")

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		if err == nil {
			_, err = tx.ExecContext(ctx, q, args...)
		}
	}
	// A cover outside the catalogue's own files is one the owner chose.
	const ownCover = `(photo_url LIKE '/photos/upload-%' OR (photo_url != '' AND photo_url NOT LIKE '/photos/%'))`
	const marked = `(status NOT IN ('none', '') OR name_zh != '' OR notes != '' OR ` + ownCover + `)`

	var want, got int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE `+marked).Scan(&want); err != nil {
		return err
	}
	exec(`INSERT INTO user_items(username, item_id, status, name_zh, notes, photo_url, updated_at)
	      SELECT ?, id, CASE status WHEN '' THEN 'none' ELSE status END, name_zh, notes,
	             CASE WHEN `+ownCover+` THEN photo_url ELSE '' END, updated_at
	      FROM items WHERE `+marked, LocalUser)
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_items WHERE username=?`, LocalUser).Scan(&got); err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("copied %d of %d marked items", got, want)
	}
	// The catalogue falls back to the item's first gallery shot; a scrape
	// fills in the ones that have none.
	exec(`UPDATE items SET photo_url = COALESCE(
	        (SELECT url FROM item_photos p WHERE p.item_id = items.id ORDER BY idx LIMIT 1), '')
	      WHERE ` + ownCover)
	if !photosHaveOwner {
		exec(`ALTER TABLE user_photos ADD COLUMN username TEXT NOT NULL DEFAULT 'anon'`)
	}
	exec(`INSERT OR IGNORE INTO uploads(name, username, created_at)
	      SELECT substr(url, 9), ?, added_at FROM user_photos WHERE url LIKE '/photos/upload-%'`, LocalUser)
	exec(`INSERT OR IGNORE INTO uploads(name, username, created_at)
	      SELECT substr(photo_url, 9), ?, updated_at FROM user_items WHERE photo_url LIKE '/photos/upload-%'`, LocalUser)
	exec(`DROP INDEX IF EXISTS idx_items_status`)
	exec(`ALTER TABLE items DROP COLUMN status`)
	exec(`ALTER TABLE items DROP COLUMN notes`)
	exec(`ALTER TABLE items DROP COLUMN name_zh`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) columnExists(ctx context.Context, table, col string) bool {
	rows, err := s.DB.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil && name == col {
			return true
		}
	}
	return false
}

func (s *Store) Close() error { return s.DB.Close() }

// --- Items ---

// UpsertCatalog writes the official catalogue. Every scraper goes through it.
// What accounts recorded is in user_items, which it cannot reach.
//
// Fields are only overwritten by a NON-EMPTY value. A listing that momentarily
// omits a price (a rendering change, an "オープン価格" placeholder) would
// otherwise wipe a good one. photo_url sticks once set; replacing a
// placeholder goes through SetPhotoURL.
func (s *Store) UpsertCatalog(ctx context.Context, it *Item) error {
	now := time.Now().Unix()
	if it.CreatedAt == 0 {
		it.CreatedAt = now
	}
	it.UpdatedAt = now
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO items(id, series, category, name, release_date, price, photo_url, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			series=excluded.series,
			category=excluded.category,
			name=CASE WHEN excluded.name != '' THEN excluded.name ELSE items.name END,
			release_date=CASE WHEN excluded.release_date != '' THEN excluded.release_date ELSE items.release_date END,
			price=CASE WHEN excluded.price != '' THEN excluded.price ELSE items.price END,
			photo_url=CASE WHEN items.photo_url != '' THEN items.photo_url ELSE excluded.photo_url END,
			updated_at=excluded.updated_at`,
		it.ID, it.Series, it.Category, it.Name, it.ReleaseDate, it.Price,
		it.PhotoURL, it.CreatedAt, it.UpdatedAt)
	return err
}

// --- Gallery photos ---

// SetItemPhotos replaces an item's gallery in one transaction. Passing an
// empty slice is a no-op rather than a wipe: a detail page that failed to
// parse should leave the pictures we already have alone.
func (s *Store) SetItemPhotos(ctx context.Context, itemID string, urls, srcs []string) error {
	if len(urls) == 0 {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_photos WHERE item_id=?`, itemID); err != nil {
		return err
	}
	for i, u := range urls {
		src := ""
		if i < len(srcs) {
			src = srcs[i]
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO item_photos(item_id, idx, url, src) VALUES(?,?,?,?)`, itemID, i, u, src); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ItemPhotos returns an item's gallery in display order.
func (s *Store) ItemPhotos(ctx context.Context, itemID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT url FROM item_photos WHERE item_id=? ORDER BY idx`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ItemPhotoSources returns the remote URL each gallery slot was fetched from,
// in slot order. Rows written before sources were recorded yield "".
func (s *Store) ItemPhotoSources(ctx context.Context, itemID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT src FROM item_photos WHERE item_id=? ORDER BY idx`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ItemsWithoutGallery lists ids that have no gallery yet, so an incremental
// run can fill the gaps without visiting every detail page.
func (s *Store) ItemsWithoutGallery(ctx context.Context, series string) ([]string, error) {
	q := `SELECT i.id FROM items i
	      WHERE NOT EXISTS (SELECT 1 FROM item_photos p WHERE p.item_id = i.id)`
	args := []any{}
	if series != "" {
		q += ` AND i.series = ?`
		args = append(args, series)
	}
	q += ` ORDER BY i.id`
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// itemSelect reads catalogue rows with one account's marks attached. Its first
// argument is the username; "" matches no row and yields the bare catalogue.
const itemSelect = `SELECT i.id, i.series, i.category, i.name, COALESCE(u.name_zh, ''),
		i.release_date, i.price, COALESCE(u.status, 'none'), COALESCE(u.notes, ''),
		COALESCE(NULLIF(u.photo_url, ''), i.photo_url), i.franchise, i.created_at, i.updated_at
	FROM items i LEFT JOIN user_items u ON u.item_id = i.id AND u.username = ?`

func scanItem(sc interface{ Scan(...any) error }) (Item, error) {
	var it Item
	err := sc.Scan(&it.ID, &it.Series, &it.Category, &it.Name, &it.NameZh, &it.ReleaseDate, &it.Price,
		&it.Status, &it.Notes, &it.PhotoURL, &it.Franchise, &it.CreatedAt, &it.UpdatedAt)
	return it, err
}

// GetItem returns the catalogue row alone, or nil when there is none.
func (s *Store) GetItem(ctx context.Context, id string) (*Item, error) {
	return s.GetItemFor(ctx, "", id)
}

// GetItemFor returns an item with username's marks attached.
func (s *Store) GetItemFor(ctx context.Context, username, id string) (*Item, error) {
	it, err := scanItem(s.DB.QueryRowContext(ctx, itemSelect+` WHERE i.id=?`, username, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (s *Store) DeleteItem(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM items WHERE id=?`, id)
	return err
}

// SetPhotoURL overwrites the cover URL, which UpsertCatalog deliberately will
// not do (it keeps whatever is already there, so a scrape can never drop a
// photo the user uploaded). Replacing a placeholder is the one case that must
// override that, and it needs a NEW url — the file is rewritten in place, so a
// browser holding the old bytes would otherwise keep showing them.
func (s *Store) SetPhotoURL(ctx context.Context, id, url string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE items SET photo_url=?, updated_at=? WHERE id=?`,
		url, time.Now().Unix(), id)
	return err
}

// SetCategory updates only an item's category (used by the recategorize pass).
func (s *Store) SetCategory(ctx context.Context, id, category string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE items SET category=? WHERE id=?`, category, id)
	return err
}

// SetPrice updates only an item's price (used by the price-normalize pass).
func (s *Store) SetPrice(ctx context.Context, id, price string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE items SET price=? WHERE id=?`, price, id)
	return err
}

func (s *Store) ListItems(ctx context.Context, f ItemFilter) ([]Item, error) {
	var conds []string
	args := []any{f.User}
	if f.Series != "" {
		conds = append(conds, "series=?")
		args = append(args, f.Series)
	}
	if f.Category != "" {
		conds = append(conds, "category=?")
		args = append(args, f.Category)
	}
	if f.Franchise != "" {
		conds = append(conds, "franchise=?")
		args = append(args, f.Franchise)
	}
	if f.Status != "" {
		conds = append(conds, "COALESCE(u.status, 'none')=?")
		args = append(args, f.Status)
	}
	if f.Marked {
		conds = append(conds, "u.status != 'none'")
	}
	if f.Search != "" {
		conds = append(conds, "(LOWER(i.name) LIKE ? OR LOWER(u.name_zh) LIKE ? OR LOWER(u.notes) LIKE ?)")
		q := "%" + strings.ToLower(f.Search) + "%"
		args = append(args, q, q, q)
	}
	if f.Since != nil {
		either := []string{"0"}
		for code, at := range f.Since {
			either = append(either, "i.series=? AND i.created_at>?")
			args = append(args, code, at)
		}
		conds = append(conds, "("+strings.Join(either, " OR ")+")")
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	// Order: items with release_date first (newest first), then undated by id desc.
	sqlStr := itemSelect + where +
		` ORDER BY (i.release_date != '') DESC, i.release_date DESC, i.id DESC`
	if f.Limit > 0 {
		sqlStr += fmt.Sprintf(" LIMIT %d OFFSET %d", f.Limit, f.Offset)
	}
	rows, err := s.DB.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// SeriesCounts returns a per-series breakdown { series -> { status -> count } }.
type StatusCounts struct {
	Total    int `json:"total"`
	None     int `json:"none"`
	Wishlist int `json:"wishlist"`
	Ordered  int `json:"ordered"` // bought, not delivered yet
	Sealed   int `json:"sealed"`
	WIP      int `json:"wip"`
	Done     int `json:"done"`
}

func (s *Store) SeriesCounts(ctx context.Context, username string) (map[string]*StatusCounts, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT i.series, COALESCE(u.status, 'none') AS st, COUNT(*)
		FROM items i LEFT JOIN user_items u ON u.item_id = i.id AND u.username = ?
		GROUP BY i.series, st`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*StatusCounts{}
	for rows.Next() {
		var series, status string
		var n int
		if err := rows.Scan(&series, &status, &n); err != nil {
			return nil, err
		}
		c, ok := out[series]
		if !ok {
			c = &StatusCounts{}
			out[series] = c
		}
		c.Total += n
		switch status {
		case "none":
			c.None += n
		case "wishlist":
			c.Wishlist += n
		case "ordered":
			c.Ordered += n
		case "sealed":
			c.Sealed += n
		case "wip":
			c.WIP += n
		case "done":
			c.Done += n
		}
	}
	return out, rows.Err()
}

// CategoriesUsed returns distinct categories that appear in at least one item, optionally scoped to a series.
func (s *Store) CategoriesUsed(ctx context.Context, series string) ([]string, error) {
	var rows *sql.Rows
	var err error
	if series == "" {
		rows, err = s.DB.QueryContext(ctx, `SELECT DISTINCT category FROM items WHERE category != '' ORDER BY category`)
	} else {
		rows, err = s.DB.QueryContext(ctx, `SELECT DISTINCT category FROM items WHERE series=? AND category != '' ORDER BY category`, series)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// --- Meta (small persistent key/value bag) ---

// GetMeta returns the stored value, or "" when the key was never set.
func (s *Store) GetMeta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO meta(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value)
	return err
}

// GetMetaTime reads a key written by SetMetaTime. Zero time = never set.
func (s *Store) GetMetaTime(ctx context.Context, key string) (time.Time, error) {
	v, err := s.GetMeta(ctx, key)
	if err != nil || v == "" {
		return time.Time{}, err
	}
	sec, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		// A corrupt value shouldn't wedge the scheduler forever; treat it as
		// "never" so the caller falls back to running now.
		return time.Time{}, nil
	}
	return time.Unix(sec, 0), nil
}

func (s *Store) SetMetaTime(ctx context.Context, key string, t time.Time) error {
	return s.SetMeta(ctx, key, strconv.FormatInt(t.Unix(), 10))
}

// ItemCount reports how many items the catalog holds. Zero means the DB was
// just created and has never been populated — see the first-run scrape in cmd.
func (s *Store) ItemCount(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM items`).Scan(&n)
	return n, err
}

// --- Audit ---

func (s *Store) Audit(ctx context.Context, username, action, itemID, detail string) {
	// Best-effort: errors are swallowed because audit failure should never break a user action.
	_, _ = s.DB.ExecContext(ctx, `INSERT INTO audit_log(ts, username, action, item_id, detail) VALUES(?,?,?,?,?)`,
		time.Now().Unix(), username, action, itemID, detail)
}

// --- Franchise ---

// SetFranchise tags a batch of items with the work they come from. Scraped
// separately from the product-line listings: /series/<slug>/ is Bandai's own
// index of which kits belong to which show, which is the only authority on a
// question the titles answer inconsistently ("ティファ・アディール" names a
// character, not a series).
//
// Only ever writes rows that already exist — the series pages also list kits
// from lines this app does not collect, and those must not appear as items
// with a franchise and nothing else.
func (s *Store) SetFranchise(ctx context.Context, ids []string, franchise string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `UPDATE items SET franchise=? WHERE id=?`)
	if err != nil {
		return 0, err
	}
	defer st.Close()
	n := 0
	for _, id := range ids {
		res, err := st.ExecContext(ctx, franchise, id)
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	return n, tx.Commit()
}

// FranchisesUsed lists the works present, optionally within one collection, so
// the filter only ever offers values that would return something.
func (s *Store) FranchisesUsed(ctx context.Context, series string) ([]string, error) {
	q := `SELECT DISTINCT franchise FROM items WHERE franchise != ''`
	args := []any{}
	if series != "" {
		q += ` AND series = ?`
		args = append(args, series)
	}
	q += ` ORDER BY franchise`
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
