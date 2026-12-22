package store

import (
	"context"
	"strings"
	"time"
)

// A scrape replaces an item's entire gallery (SetItemPhotos deletes then
// re-inserts), so the owner's own photos cannot live there — the next refresh
// would erase them. They are the one kind of picture in this app that cannot
// be re-downloaded, so they get their own table.

// UploadPrefix starts the name of every file an account uploaded. Scraped files
// are named after the item they belong to, so the two never collide.
const UploadPrefix = "upload-"

// CatalogPhoto reports whether url names one of the catalogue's own files, as
// opposed to an upload or a picture hosted elsewhere.
func CatalogPhoto(url string) bool {
	return url == "" || strings.HasPrefix(url, "/photos/") && !strings.HasPrefix(url, "/photos/"+UploadPrefix)
}

// UserPhoto is a picture an account added to an item. Only that account sees
// it.
type UserPhoto struct {
	ID      int64  `json:"id"`
	URL     string `json:"url"`
	Caption string `json:"caption"`
	AddedAt int64  `json:"addedAt"`
}

// AddUserPhoto appends a photo to an item and returns it.
func (s *Store) AddUserPhoto(ctx context.Context, username, itemID, url, caption string) (*UserPhoto, error) {
	now := time.Now().Unix()
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO user_photos(username, item_id, url, caption, added_at) VALUES(?,?,?,?,?)`,
		username, itemID, url, caption, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &UserPhoto{ID: id, URL: url, Caption: caption, AddedAt: now}, nil
}

// UserPhotos lists the photos username added to an item, oldest first.
func (s *Store) UserPhotos(ctx context.Context, username, itemID string) ([]UserPhoto, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, url, caption, added_at FROM user_photos WHERE username=? AND item_id=? ORDER BY id`, username, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserPhoto
	for rows.Next() {
		var p UserPhoto
		if err := rows.Scan(&p.ID, &p.URL, &p.Caption, &p.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteUserPhoto removes one, scoped to its owner and item so an id cannot
// reach another account's pictures. Reports whether a row actually went away, so the
// caller doesn't log a deletion that never happened.
func (s *Store) DeleteUserPhoto(ctx context.Context, username, itemID string, id int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM user_photos WHERE id=? AND username=? AND item_id=?`, id, username, itemID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// UserPhotoCounts returns how many photos username added to each item, for the
// list view.
func (s *Store) UserPhotoCounts(ctx context.Context, username string) (map[string]int, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT item_id, COUNT(*) FROM user_photos WHERE username=? GROUP BY item_id`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
