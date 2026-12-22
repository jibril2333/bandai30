package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// oldSchema is what a database looked like when it held one person's
// collection inside the catalogue table.
const oldSchema = `
CREATE TABLE items (
    id TEXT PRIMARY KEY, series TEXT NOT NULL, category TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
    name_zh TEXT NOT NULL DEFAULT '', release_date TEXT NOT NULL DEFAULT '', price TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'none', notes TEXT NOT NULL DEFAULT '', photo_url TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX idx_items_status ON items(status);
CREATE TABLE item_photos (item_id TEXT NOT NULL, idx INTEGER NOT NULL, url TEXT NOT NULL, PRIMARY KEY (item_id, idx),
    FOREIGN KEY (item_id) REFERENCES items(id) ON DELETE CASCADE);
CREATE TABLE users (username TEXT PRIMARY KEY, password_hash TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE user_photos (id INTEGER PRIMARY KEY AUTOINCREMENT, item_id TEXT NOT NULL, url TEXT NOT NULL,
    caption TEXT NOT NULL DEFAULT '', added_at INTEGER NOT NULL,
    FOREIGN KEY (item_id) REFERENCES items(id) ON DELETE CASCADE);
CREATE INDEX idx_user_photos_item ON user_photos(item_id, id);
INSERT INTO items(id, series, name, name_zh, status, notes, photo_url, created_at, updated_at) VALUES
    ('01_1', '30MS', 'plain',    '',   'none',     '',     '/photos/01_1.jpg',          1, 1),
    ('01_2', '30MS', 'owned',    '',   'sealed',   'note', '/photos/01_2.jpg',          1, 1),
    ('01_3', '30MS', 'noted',    '',   'none',     'only', '/photos/01_3.jpg',          1, 1),
    ('01_4', '30MS', 'covered',  '',   'wishlist', '',     '/photos/upload-x.jpg',      1, 1),
    ('01_5', '30MS', 'external', '',   'none',     '',     'https://example.com/a.jpg', 1, 1),
    ('01_6', '30MS', 'named',    '名', 'none',     '',     '',                          1, 1);
INSERT INTO item_photos VALUES ('01_4', 0, '/photos/01_4_1.jpg'), ('01_4', 1, '/photos/01_4_2.jpg');
INSERT INTO user_photos(item_id, url, added_at) VALUES ('01_2', '/photos/upload-y.jpg', 7);`

func TestMigrateToAccounts(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "bandai30.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(oldSchema); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if files, _ := ListBackups(filepath.Join(dir, "backups")); len(files) != 1 {
		t.Errorf("%d snapshots before the migration, want 1", len(files))
	}
	if n, err := st.AdoptLocal(ctx, "rei"); err != nil || n != 5 {
		t.Errorf("adopted %d (%v), want 5", n, err)
	}
	st.Close()
	// Every start runs the migration again.
	if st, err = Open(path); err != nil {
		t.Fatalf("second start: %v", err)
	}
	defer st.Close()
	if files, _ := ListBackups(filepath.Join(dir, "backups")); len(files) != 1 {
		t.Errorf("a second start took another snapshot")
	}

	type row struct{ status, notes, nameZh, photo string }
	for id, want := range map[string]struct{ mine, everyone row }{
		"01_1": {row{"none", "", "", "/photos/01_1.jpg"}, row{"none", "", "", "/photos/01_1.jpg"}},
		"01_2": {row{"sealed", "note", "", "/photos/01_2.jpg"}, row{"none", "", "", "/photos/01_2.jpg"}},
		"01_3": {row{"none", "only", "", "/photos/01_3.jpg"}, row{"none", "", "", "/photos/01_3.jpg"}},
		"01_4": {row{"wishlist", "", "", "/photos/upload-x.jpg"}, row{"none", "", "", "/photos/01_4_1.jpg"}},
		"01_5": {row{"none", "", "", "https://example.com/a.jpg"}, row{"none", "", "", ""}},
		"01_6": {row{"none", "", "名", ""}, row{"none", "", "", ""}},
	} {
		for user, w := range map[string]row{"rei": want.mine, "": want.everyone, "aki": want.everyone} {
			it, err := st.GetItemFor(ctx, user, id)
			if err != nil || it == nil {
				t.Fatalf("%s: %v", id, err)
			}
			if got := (row{it.Status, it.Notes, it.NameZh, it.PhotoURL}); got != w {
				t.Errorf("%s as %q = %+v, want %+v", id, user, got, w)
			}
		}
	}
	for _, name := range []string{"upload-x.jpg", "upload-y.jpg"} {
		if o, _ := st.UploadOwner(ctx, name); o != "rei" {
			t.Errorf("%s belongs to %q", name, o)
		}
	}
	if p, _ := st.UserPhotos(ctx, "rei", "01_2"); len(p) != 1 {
		t.Errorf("own photo lost: %v", p)
	}
	if p, _ := st.UserPhotos(ctx, "aki", "01_2"); len(p) != 0 {
		t.Errorf("own photo visible to another account: %v", p)
	}
}

func TestRegister(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	if err := st.CreateInvite(ctx, "code"); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "wrong", "aki", "h"); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("unknown code: %v", err)
	}
	if u, _ := st.GetUser(ctx, "aki"); u != nil {
		t.Error("a refused registration left an account behind")
	}
	if err := st.Register(ctx, "code", "aki", "h"); err != nil {
		t.Fatal(err)
	}
	if u, _ := st.GetUser(ctx, "aki"); u == nil || u.IsAdmin {
		t.Errorf("registered as %+v, want an ordinary account", u)
	}
	if err := st.Register(ctx, "code", "ken", "h"); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("a spent code: %v", err)
	}
	if err := st.CreateInvite(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "second", "aki", "h"); !errors.Is(err, ErrUsernameTaken) {
		t.Errorf("a taken name: %v", err)
	}
	if ok, _ := st.InviteUsable(ctx, "second"); !ok {
		t.Error("a taken name spent the invite")
	}
	if gone, _ := st.DeleteInvite(ctx, "code"); gone {
		t.Error("a used invite was deleted")
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	if err := st.CreateUser(ctx, "rei", "h", true); err != nil {
		t.Fatal(err)
	}
	hour := time.Now().Add(time.Hour).Unix()
	for tok, exp := range map[string]int64{"here": hour, "elsewhere": hour, "old": time.Now().Unix() - 1} {
		if err := st.CreateSession(ctx, tok, "rei", exp); err != nil {
			t.Fatal(err)
		}
	}
	who := func(tok string) string {
		u, err := st.LookupSession(ctx, tok)
		if err != nil {
			t.Fatal(err)
		}
		if u == nil {
			return ""
		}
		return u.Username
	}
	if who("here") != "rei" || who("old") != "" || who("nope") != "" || who("") != "" {
		t.Error("session lookup")
	}
	// A backup is a copy of this file; it must not contain a usable cookie.
	path, err := func() (string, error) {
		if err := st.UpsertCatalog(ctx, &Item{ID: "01_1", Series: "30MS", Name: "n"}); err != nil {
			return "", err
		}
		return st.Backup(ctx, t.TempDir())
	}()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "elsewhere") {
		t.Error("the session cookie is stored as is")
	}
	if err := st.SetPassword(ctx, "rei", "h2", "here"); err != nil {
		t.Fatal(err)
	}
	if who("here") != "rei" || who("elsewhere") != "" {
		t.Error("changing the password must end every other session and only those")
	}
}
