package store

import (
	"context"
	"path/filepath"
	"testing"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// What an account recorded is irreplaceable — it exists nowhere but this
// database, and a scrape runs over every item every week.
func TestUpsertCatalogKeepsUserFields(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	if err := st.ImportItem(ctx, "rei", &Item{
		ID: "01_1", Series: "30MS", Category: "Sisters", Name: "old name",
		NameZh: "我的中文名", ReleaseDate: "2024-01", Price: "800",
		Status: "sealed", Notes: "在做记录", PhotoURL: "/photos/upload-mine.jpg",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := st.UpsertCatalog(ctx, &Item{
		ID: "01_1", Series: "30MS", Category: "Option Body", Name: "新しい名前",
		ReleaseDate: "2024-02", Price: "880", PhotoURL: "/photos/01_1.jpg",
	}); err != nil {
		t.Fatalf("catalog upsert: %v", err)
	}

	got, err := st.GetItemFor(ctx, "rei", "01_1")
	if err != nil || got == nil {
		t.Fatalf("get: %v", err)
	}
	official, _ := st.GetItem(ctx, "01_1")
	for _, c := range []struct{ field, got, want string }{
		// Official fields follow the catalogue.
		{"name", got.Name, "新しい名前"},
		{"price", got.Price, "880"},
		{"releaseDate", got.ReleaseDate, "2024-02"},
		{"category", got.Category, "Option Body"},
		// The account's, untouched.
		{"status", got.Status, "sealed"},
		{"nameZh", got.NameZh, "我的中文名"},
		{"notes", got.Notes, "在做记录"},
		{"photoUrl", got.PhotoURL, "/photos/upload-mine.jpg"},
		// And no part of it in the catalogue everyone reads.
		{"official status", official.Status, "none"},
		{"official nameZh", official.NameZh, ""},
		{"official notes", official.Notes, ""},
		{"official photoUrl", official.PhotoURL, "/photos/01_1.jpg"},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.field, c.got, c.want)
		}
	}
}

// A listing that renders without a price (a markup change, an "オープン価格"
// placeholder) must not blank the price we already have.
func TestUpsertCatalogIgnoresEmptyOfficialValues(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	if err := st.UpsertCatalog(ctx, &Item{
		ID: "01_2", Series: "30MM", Category: "Mecha", Name: "アルト",
		ReleaseDate: "2024-03", Price: "2200", Status: "none",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := st.UpsertCatalog(ctx, &Item{
		ID: "01_2", Series: "30MM", Category: "Mecha", Name: "", // all blank
		ReleaseDate: "", Price: "", Status: "none",
	}); err != nil {
		t.Fatalf("second upsert: %v", err)
	}

	got, _ := st.GetItem(ctx, "01_2")
	if got.Name != "アルト" || got.Price != "2200" || got.ReleaseDate != "2024-03" {
		t.Errorf("blank scrape overwrote data: name=%q price=%q date=%q",
			got.Name, got.Price, got.ReleaseDate)
	}
}

// Two accounts, one catalogue: neither sees or changes the other's marks, and
// a patch leaves the fields it does not name alone.
func TestUserItemsAreSeparate(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	if err := st.UpsertCatalog(ctx, &Item{ID: "01_3", Series: "30MF", Name: "n"}); err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	patch := func(user string, p UserPatch) {
		t.Helper()
		if err := st.PatchUserItem(ctx, user, "01_3", p); err != nil {
			t.Fatal(err)
		}
	}
	patch("rei", UserPatch{Status: str("sealed"), Notes: str("rei 的备注")})
	patch("aki", UserPatch{Status: str("wishlist")})
	patch("rei", UserPatch{Status: str("done")})
	patch("aki", UserPatch{NameZh: str("甲")})
	patch("aki", UserPatch{NameZh: str("")}) // clearing is not the same as absent

	for _, c := range []struct{ user, status, notes string }{
		{"rei", "done", "rei 的备注"}, {"aki", "wishlist", ""}, {"", "none", ""},
	} {
		got, err := st.GetItemFor(ctx, c.user, "01_3")
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != c.status || got.Notes != c.notes || got.NameZh != "" {
			t.Errorf("%q sees status=%q notes=%q nameZh=%q", c.user, got.Status, got.Notes, got.NameZh)
		}
		counts, err := st.SeriesCounts(ctx, c.user)
		if err != nil {
			t.Fatal(err)
		}
		if n := counts["30MF"]; n.Total != 1 || (c.user == "rei") != (n.Done == 1) || (c.user == "aki") != (n.Wishlist == 1) {
			t.Errorf("%q counts = %+v", c.user, *n)
		}
		marked, err := st.ListItems(ctx, ItemFilter{User: c.user, Marked: true})
		if err != nil {
			t.Fatal(err)
		}
		if (len(marked) == 1) != (c.user != "") {
			t.Errorf("%q has %d marked", c.user, len(marked))
		}
	}
	// Notes are searchable by whoever wrote them and nobody else.
	for user, want := range map[string]int{"rei": 1, "aki": 0, "": 0} {
		got, err := st.ListItems(ctx, ItemFilter{User: user, Search: "的备注"})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != want {
			t.Errorf("%q finds %d items by rei's note, want %d", user, len(got), want)
		}
	}
}
