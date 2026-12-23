package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Collection is one product line (e.g. 30MS, METAL BUILD). Its Code matches
// Item.Series, so items join to collections via series == code.
type Collection struct {
	Code       string `json:"code"`
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	Family     string `json:"family"`
	Tagline    string `json:"tagline"`
	Color      string `json:"color"`
	Scraper    string `json:"scraper"`
	ScraperArg string `json:"scraperArg"`
	Type       string `json:"type"` // "kit" | "finished"
	SortOrder  int    `json:"sortOrder"`
}

// InsertCollectionIfAbsent adds a collection only if its code isn't present, so
// startup seeding never overwrites user edits.
func (s *Store) InsertCollectionIfAbsent(ctx context.Context, c *Collection) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `
		INSERT OR IGNORE INTO collections(code, slug, name, family, tagline, color, scraper, scraper_arg, type, sort_order)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		c.Code, c.Slug, c.Name, c.Family, c.Tagline, c.Color, c.Scraper, c.ScraperArg, c.Type, c.SortOrder)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) ListCollections(ctx context.Context) ([]Collection, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT code, slug, name, family, tagline, color, scraper, scraper_arg, type, sort_order
		FROM collections ORDER BY sort_order, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Collection
	for rows.Next() {
		var c Collection
		if err := rows.Scan(&c.Code, &c.Slug, &c.Name, &c.Family, &c.Tagline, &c.Color, &c.Scraper, &c.ScraperArg, &c.Type, &c.SortOrder); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetCollectionBySlug(ctx context.Context, slug string) (*Collection, error) {
	return s.scanCollection(s.DB.QueryRowContext(ctx, `
		SELECT code, slug, name, family, tagline, color, scraper, scraper_arg, type, sort_order
		FROM collections WHERE slug=?`, slug))
}

func (s *Store) scanCollection(row *sql.Row) (*Collection, error) {
	var c Collection
	err := row.Scan(&c.Code, &c.Slug, &c.Name, &c.Family, &c.Tagline, &c.Color, &c.Scraper, &c.ScraperArg, &c.Type, &c.SortOrder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// MarkImported records that a collection's first import has finished. Only the
// first call has an effect; seeding resets it when the listings change.
func (s *Store) MarkImported(ctx context.Context, code string, at time.Time) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE collections SET imported_at=? WHERE code=? AND imported_at=0`, at.Unix(), code)
	return err
}

// NewSince returns, per collection, the time after which an item counts as
// newly added: the later of cutoff and the end of that collection's first
// import. Without the second bound, adding a product line marks its entire
// back catalogue as new for as long as the window lasts.
//
// A collection whose first import has not finished is absent, so none of its
// items qualify.
func (s *Store) NewSince(ctx context.Context, cutoff time.Time) (map[string]int64, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT code, MAX(imported_at, ?) FROM collections WHERE imported_at > 0`, cutoff.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var code string
		var since int64
		if err := rows.Scan(&code, &since); err != nil {
			return nil, err
		}
		out[code] = since
	}
	return out, rows.Err()
}

// Covers returns, per collection, the catalogue photos of up to n of its latest
// released products, newest first. today is YYYY-MM-DD.
//
// Colour variants of one product come out on the same day with near-identical
// photos, so a release date contributes a single item. Accessories (parts,
// decals, and the outfits 30MS files under Coordination) do not represent the
// collection and are left out.
func (s *Store) Covers(ctx context.Context, today string, n int) (map[string][]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		WITH perDate AS (
			SELECT series, photo_url, release_date,
			       ROW_NUMBER() OVER (PARTITION BY series, release_date ORDER BY id) AS nth
			FROM items
			WHERE photo_url != '' AND release_date != '' AND release_date <= ?
			  AND category NOT LIKE '%Option%' AND category NOT LIKE '%Decal%'
			  AND category NOT IN ('Coordination', 'デカール', 'その他')
		), latest AS (
			SELECT series, photo_url,
			       ROW_NUMBER() OVER (PARTITION BY series ORDER BY release_date DESC) AS place
			FROM perDate WHERE nth = 1
		)
		SELECT series, photo_url FROM latest WHERE place <= ? ORDER BY series, place`, today, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var series, url string
		if err := rows.Scan(&series, &url); err != nil {
			return nil, err
		}
		out[series] = append(out[series], url)
	}
	return out, rows.Err()
}
