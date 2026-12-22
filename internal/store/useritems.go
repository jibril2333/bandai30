package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// UserPatch is a change to what an account recorded about an item. A nil field
// is left as it is.
type UserPatch struct {
	Status   *string
	NameZh   *string
	Notes    *string
	PhotoURL *string // own cover; "" returns to the catalogue's
}

// PatchUserItem applies p to username's record of an item, creating it if
// this is the first thing they say about it.
func (s *Store) PatchUserItem(ctx context.Context, username, itemID string, p UserPatch) error {
	// One statement rather than read-modify-write, so two quick changes to
	// different fields cannot undo each other.
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO user_items(username, item_id, status, name_zh, notes, photo_url, updated_at)
		VALUES(?1, ?2, COALESCE(?3, 'none'), COALESCE(?4, ''), COALESCE(?5, ''), COALESCE(?6, ''), ?7)
		ON CONFLICT(username, item_id) DO UPDATE SET
			status=COALESCE(?3, status), name_zh=COALESCE(?4, name_zh),
			notes=COALESCE(?5, notes), photo_url=COALESCE(?6, photo_url), updated_at=?7`,
		username, itemID, p.Status, p.NameZh, p.Notes, p.PhotoURL, time.Now().Unix())
	return err
}

// ImportItem restores one exported item: the catalogue row, and the marks as
// username's.
func (s *Store) ImportItem(ctx context.Context, username string, it *Item) error {
	cat, own := *it, UserPatch{Status: &it.Status, NameZh: &it.NameZh, Notes: &it.Notes, PhotoURL: new(string)}
	if !CatalogPhoto(it.PhotoURL) {
		own.PhotoURL, cat.PhotoURL = &it.PhotoURL, ""
	}
	if err := s.UpsertCatalog(ctx, &cat); err != nil {
		return err
	}
	return s.PatchUserItem(ctx, username, it.ID, own)
}

// --- Uploads ---

func (s *Store) AddUpload(ctx context.Context, name, username string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO uploads(name, username, created_at) VALUES(?,?,?)`,
		name, username, time.Now().Unix())
	return err
}

// UploadOwner returns who uploaded a file, or "" when nobody is on record.
func (s *Store) UploadOwner(ctx context.Context, name string) (string, error) {
	var u string
	err := s.DB.QueryRowContext(ctx, `SELECT username FROM uploads WHERE name=?`, name).Scan(&u)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return u, err
}
