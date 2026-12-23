package store

import (
	"context"
	"slices"
	"testing"
)

func TestCovers(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	for _, it := range []Item{
		{ID: "a", Series: "GUNPLA", Category: "HG", ReleaseDate: "2026-10-03", PhotoURL: "/photos/a.jpg"},
		{ID: "b", Series: "GUNPLA", Category: "MG", ReleaseDate: "2026-12", PhotoURL: "/photos/b.jpg"},
		{ID: "c1", Series: "GUNPLA", Category: "HG", ReleaseDate: "2026-11-07", PhotoURL: "/photos/c1.jpg"},
		{ID: "c2", Series: "GUNPLA", Category: "HG", ReleaseDate: "2026-11-07", PhotoURL: "/photos/c2.jpg"},
		{ID: "old", Series: "GUNPLA", Category: "HG", ReleaseDate: "2020-01", PhotoURL: "/photos/old.jpg"},
		{ID: "future", Series: "GUNPLA", Category: "HG", ReleaseDate: "2027-01", PhotoURL: "/photos/future.jpg"},
		{ID: "undated", Series: "GUNPLA", Category: "HG", PhotoURL: "/photos/undated.jpg"},
		{ID: "bare", Series: "GUNPLA", Category: "HG", ReleaseDate: "2026-12-05"},
		{ID: "decal", Series: "GUNPLA", Category: "デカール", ReleaseDate: "2026-12-06", PhotoURL: "/photos/decal.jpg"},
		{ID: "outfit", Series: "30MM", Category: "Coordination", ReleaseDate: "2026-12-08", PhotoURL: "/photos/outfit.jpg"},
		{ID: "part", Series: "30MM", Category: "Option Parts Set", ReleaseDate: "2026-12-07", PhotoURL: "/photos/part.jpg"},
		{ID: "mecha", Series: "30MM", Category: "Mecha", ReleaseDate: "2025-04", PhotoURL: "/photos/mecha.jpg"},
	} {
		if err := st.UpsertCatalog(ctx, &it); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Covers(ctx, "2026-12-24", 3)
	if err != nil {
		t.Fatal(err)
	}
	for series, want := range map[string][]string{
		"GUNPLA": {"/photos/b.jpg", "/photos/c1.jpg", "/photos/a.jpg"},
		"30MM":   {"/photos/mecha.jpg"},
	} {
		if !slices.Equal(got[series], want) {
			t.Errorf("%s: got %v, want %v", series, got[series], want)
		}
	}
	if len(got) != 2 {
		t.Errorf("collections: %v", got)
	}
}
