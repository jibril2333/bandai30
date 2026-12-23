package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/rei/bandai30/internal/auth"
	"github.com/rei/bandai30/internal/scrape"
	"github.com/rei/bandai30/internal/store"
)

type testSite struct {
	t  *testing.T
	h  http.Handler
	st *store.Store

	photos string // the directory behind /photos/
}

// newSite is a server with one item, an administrator "rei" and an ordinary
// account "aki", both with the password "password".
func newSite(t *testing.T, noAuth *store.User) *testSite {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "bandai30.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	photos := filepath.Join(dir, "photos")
	if err := os.MkdirAll(photos, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(photos, "01_1.jpg"), []byte("official"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertCatalog(ctx, &store.Item{
		ID: "01_1", Series: "30MS", Category: "Sisters", Name: "リシェッタ", Price: "2200",
		ReleaseDate: "2024-01", PhotoURL: "/photos/01_1.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("password")
	if err != nil {
		t.Fatal(err)
	}
	for name, admin := range map[string]bool{"rei": true, "aki": false} {
		if err := st.CreateUser(ctx, name, hash, admin); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{Store: st, Scraper: scrape.New(st, photos), PhotosDir: photos, NoAuth: noAuth,
		BaseCtx: ctx, WebFS: fstest.MapFS{"index.html": {Data: []byte("<html>")}}}
	return &testSite{t: t, h: s.Handler(), st: st, photos: photos}
}

func (s *testSite) do(cookie, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	return w
}

func (s *testSite) login(name string) string {
	s.t.Helper()
	w := s.do("", "POST", "/api/auth/login", `{"username":"`+name+`","password":"password"}`)
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		s.t.Fatalf("login as %s: %d %s", name, w.Code, w.Body)
	}
	c := w.Result().Cookies()[0]
	return c.Name + "=" + c.Value
}

func (s *testSite) upload(cookie string) string {
	s.t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	f, _ := m.CreateFormFile("file", "a.jpg")
	_, _ = io.WriteString(f, "mine")
	m.Close()
	r := httptest.NewRequest("POST", "/api/upload", &b)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("Cookie", cookie)
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	var out struct{ URL string }
	if json.Unmarshal(w.Body.Bytes(), &out); out.URL == "" {
		s.t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	return out.URL
}

// Every route, and who it turns away. A route missing from this table fails
// the test: adding one means deciding who it is for.
func TestAccess(t *testing.T) {
	const everyone, users, admins = 0, 1, 2
	routes := map[string]int{
		"GET /api/health": everyone, "GET /api/auth/me": everyone,
		"POST /api/auth/login": everyone, "POST /api/auth/logout": everyone, "POST /api/auth/register": everyone,
		"POST /api/auth/passkey/begin": everyone, "POST /api/auth/passkey/finish": everyone,
		"GET /api/items": everyone, "GET /api/items/{id}": everyone, "GET /api/collections": everyone,
		"GET /api/stats": everyone, "GET /api/categories": everyone, "GET /api/franchises": everyone,
		"GET /photos/{name}": everyone, "GET /photos/thumb/{name}": everyone,

		"PUT /api/items/{id}": users, "POST /api/upload": users, "GET /api/export": users,
		"GET /api/items/{id}/photos": users, "POST /api/items/{id}/photos": users, "DELETE /api/items/{id}/photos/{photoID}": users,
		"PUT /api/account/password": users, "GET /api/account/passkeys": users, "POST /api/account/passkeys/begin": users,
		"POST /api/account/passkeys/finish": users, "DELETE /api/account/passkeys/{id}": users,

		"POST /api/items": admins, "DELETE /api/items/{id}": admins, "POST /api/import": admins,
		"POST /api/scrape": admins, "POST /api/scrape/{slug}": admins, "GET /api/scrape/status": admins,
		"POST /api/franchises/refresh": admins, "GET /api/settings": admins, "PUT /api/settings": admins,
		"POST /api/settings/ntfy-test": admins, "GET /api/backups": admins, "POST /api/backups": admins,
		"GET /api/backups/{name}": admins, "GET /api/invites": admins, "POST /api/invites": admins,
		"DELETE /api/invites/{code}": admins,
	}

	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`"((?:GET|POST|PUT|DELETE) /[^"]*)"`).FindAllStringSubmatch(string(src), -1) {
		if _, ok := routes[m[1]]; !ok {
			t.Errorf("%s is not in the access table", m[1])
		}
	}

	s := newSite(t, nil)
	visitor, aki := "", s.login("aki")
	fill := strings.NewReplacer("{photoID}", "999", "{name}", "nothing.db", "{slug}", "nothing", "{code}", "nothing", "{id}", "nothing")
	for route, who := range routes {
		method, path, _ := strings.Cut(route, " ")
		path = fill.Replace(path)
		asVisitor := s.do(visitor, method, path, `{}`).Code
		if (asVisitor == 401) != (who >= users) && route != "POST /api/auth/login" {
			t.Errorf("%s as a visitor: %d", route, asVisitor)
		}
		if strings.HasPrefix(path, "/api/auth/") {
			continue // logging out would end the session under test
		}
		if got := s.do(aki, method, path, `{}`).Code; (got == 403) != (who == admins) || got == 401 {
			t.Errorf("%s as an ordinary account: %d", route, got)
		}
	}
}

func TestMarksArePrivate(t *testing.T) {
	s := newSite(t, nil)
	rei, aki := s.login("rei"), s.login("aki")

	// The whole item goes back, as pages from before accounts existed do.
	w := s.do(rei, "PUT", "/api/items/01_1", `{"id":"01_1","name":"改名","price":"1","series":"X","releaseDate":"1999",
		"status":"sealed","nameZh":"莉榭塔","notes":"secret","photoUrl":"/photos/01_1.jpg","myPhotos":2,"isNew":true}`)
	if w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	get := func(cookie string) (it store.Item) {
		t.Helper()
		w := s.do(cookie, "GET", "/api/items/01_1", "")
		if err := json.Unmarshal(w.Body.Bytes(), &it); err != nil {
			t.Fatal(err)
		}
		return
	}
	mine := get(rei)
	if mine.Status != "sealed" || mine.NameZh != "莉榭塔" || mine.Notes != "secret" {
		t.Errorf("own marks: %+v", mine)
	}
	if mine.Name != "リシェッタ" || mine.Price != "2200" || mine.Series != "30MS" || mine.ReleaseDate != "2024-01" {
		t.Errorf("official data was altered: %+v", mine)
	}
	for who, cookie := range map[string]string{"visitor": "", "aki": aki} {
		if it := get(cookie); it.Status != "none" || it.NameZh != "" || it.Notes != "" {
			t.Errorf("%s sees rei's marks: %+v", who, it)
		}
		for _, path := range []string{"/api/items", "/api/items?q=secret", "/api/items?marked=1", "/api/items?status=sealed", "/api/stats"} {
			if b := s.do(cookie, "GET", path, "").Body.String(); strings.Contains(b, "secret") || strings.Contains(b, "莉榭塔") || strings.Contains(b, `"sealed":1`) {
				t.Errorf("%s: %s leaks rei's marks: %s", who, path, b)
			}
		}
	}

	// A cover sent back unchanged is not a choice: it must go on following the
	// catalogue.
	if err := s.st.SetPhotoURL(context.Background(), "01_1", "/photos/01_1_1.jpg?v=2"); err != nil {
		t.Fatal(err)
	}
	if it := get(rei); it.PhotoURL != "/photos/01_1_1.jpg" {
		t.Errorf("cover stuck at %q", it.PhotoURL)
	}
	if w := s.do(rei, "PUT", "/api/items/01_1", `{"status":"lost"}`); w.Code != 400 {
		t.Errorf("made-up status: %d", w.Code)
	}
}

func TestUploadsArePrivate(t *testing.T) {
	s := newSite(t, nil)
	rei, aki := s.login("rei"), s.login("aki")
	url := s.upload(aki)
	if w := s.do(aki, "POST", "/api/items/01_1/photos", `{"url":"`+url+`"}`); w.Code != 200 {
		t.Fatalf("attach: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{url, strings.Replace(url, "/photos/", "/photos/thumb/", 1)} {
		w := s.do(aki, "GET", path, "")
		if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "private") {
			t.Errorf("%s as its owner: %d, Cache-Control %q", path, w.Code, w.Header().Get("Cache-Control"))
		}
		// Not even an administrator: it is not part of running the site.
		for who, cookie := range map[string]string{"visitor": "", "rei": rei} {
			if w := s.do(cookie, "GET", path, ""); w.Code != 404 {
				t.Errorf("%s as %s: %d", path, who, w.Code)
			}
		}
	}
	if w := s.do("", "GET", "/photos/01_1.jpg", ""); w.Code != 200 {
		t.Errorf("catalogue photo as a visitor: %d", w.Code)
	}
	if w := s.do(rei, "POST", "/api/items/01_1/photos", `{"url":"`+url+`"}`); w.Code != 400 {
		t.Errorf("attaching someone else's upload: %d", w.Code)
	}
	if w := s.do(rei, "PUT", "/api/items/01_1", `{"photoUrl":"`+url+`"}`); w.Code != 400 {
		t.Errorf("someone else's upload as a cover: %d", w.Code)
	}
	if w := s.do(rei, "DELETE", "/api/items/01_1/photos/1", ""); w.Code != 404 {
		t.Errorf("deleting someone else's photo: %d", w.Code)
	}
	if b := s.do(rei, "GET", "/api/items/01_1", "").Body.String(); strings.Contains(b, "upload-") {
		t.Errorf("item lists someone else's photo: %s", b)
	}
}

func TestLoginLimit(t *testing.T) {
	s := newSite(t, nil)
	try := func(name, pw string) int {
		return s.do("", "POST", "/api/auth/login", `{"username":"`+name+`","password":"`+pw+`"}`).Code
	}
	if try("Rei ", "password") != 200 {
		t.Error("the name should match whatever its case")
	}
	for i := range 5 {
		if c := try("rei", "wrong"); c != 401 {
			t.Fatalf("wrong password %d: %d", i+1, c)
		}
	}
	if c := try("rei", "password"); c != 429 {
		t.Errorf("sixth attempt: %d, want 429 even with the right password", c)
	}
}

func TestRegisterAndPassword(t *testing.T) {
	s := newSite(t, nil)
	rei := s.login("rei")
	var inv struct{ Code string }
	if err := json.Unmarshal(s.do(rei, "POST", "/api/invites", "").Body.Bytes(), &inv); err != nil || inv.Code == "" {
		t.Fatal("no invite")
	}
	reg := func(code, name, pw string) *httptest.ResponseRecorder {
		return s.do("", "POST", "/api/auth/register", `{"invite":"`+code+`","username":"`+name+`","password":"`+pw+`"}`)
	}
	for what, w := range map[string]*httptest.ResponseRecorder{
		"no invite": reg("", "ken", "password1"), "short password": reg(inv.Code, "ken", "short"),
		"reserved name": reg(inv.Code, "anon", "password1"), "bad name": reg(inv.Code, "a b", "password1"),
	} {
		if w.Code != 400 {
			t.Errorf("%s: %d", what, w.Code)
		}
	}
	if w := reg(inv.Code, "AKI", "password1"); w.Code != 409 {
		t.Errorf("taken name: %d", w.Code)
	}
	w := reg(inv.Code, "ken", "password1")
	if w.Code != 200 {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	ken := w.Result().Cookies()[0].Name + "=" + w.Result().Cookies()[0].Value
	if b := s.do(ken, "GET", "/api/auth/me", "").Body.String(); !strings.Contains(b, `"username":"ken"`) || !strings.Contains(b, `"admin":false`) {
		t.Errorf("signed in as %s", b)
	}
	if w := s.do(ken, "PUT", "/api/account/password", `{"current":"nope","next":"password2"}`); w.Code != 400 {
		t.Errorf("wrong current password: %d", w.Code)
	}
	if w := s.do(ken, "PUT", "/api/account/password", `{"current":"password1","next":"password2"}`); w.Code != 200 {
		t.Errorf("change password: %d %s", w.Code, w.Body)
	}
	if w := s.do(ken, "GET", "/api/account/passkeys", ""); w.Code != 200 {
		t.Errorf("changing the password ended the session it was changed from")
	}
}

// Another site's page can make a browser send requests here, cookie and all.
func TestCrossOriginWritesRefused(t *testing.T) {
	s := newSite(t, nil)
	r := httptest.NewRequest("PUT", "/api/items/01_1", strings.NewReader(`{"status":"done"}`))
	r.Header.Set("Cookie", s.login("rei"))
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("cross-site write: %d", w.Code)
	}
}

func TestNoAuth(t *testing.T) {
	s := newSite(t, &store.User{Username: store.LocalUser, IsAdmin: true})
	if w := s.do("", "PUT", "/api/items/01_1", `{"status":"done"}`); w.Code != 200 {
		t.Errorf("save with login off: %d", w.Code)
	}
	if w := s.do("", "GET", "/api/settings", ""); w.Code != 200 {
		t.Errorf("settings with login off: %d", w.Code)
	}
	if w := s.do("", "POST", "/api/account/passkeys/begin", ""); w.Code != 404 {
		t.Errorf("passkeys with login off: %d", w.Code)
	}
}

// new=1 returns what the list marks as new, and nothing else.
func TestNewItems(t *testing.T) {
	s := newSite(t, nil)
	ctx := context.Background()
	if _, err := s.st.SeedCollections(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	add := func(id, series string, age time.Duration) {
		t.Helper()
		if err := s.st.UpsertCatalog(ctx, &store.Item{ID: id, Series: series, Name: id}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.st.DB.ExecContext(ctx, `UPDATE items SET created_at=? WHERE id=?`, now.Add(-age).Unix(), id); err != nil {
			t.Fatal(err)
		}
	}
	const day = 24 * time.Hour
	add("01_1", "30MS", 40*day)
	add("ms-old", "30MS", 8*day)
	add("ms-new", "30MS", 2*day)
	add("mm-new", "30MM", 6*day)
	add("mp-first", "30MP", day) // its first import has not finished
	ids := func(cookie, query string) string {
		t.Helper()
		var list []struct {
			ID    string
			IsNew bool
		}
		w := s.do(cookie, "GET", "/api/items"+query, "")
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || list == nil {
			t.Fatalf("%s: %v %s", query, err, w.Body)
		}
		var got []string
		for _, it := range list {
			if it.IsNew {
				got = append(got, it.ID)
			} else if strings.Contains(query, "new=1") {
				t.Errorf("%s returned %s, which is not new", query, it.ID)
			}
		}
		slices.Sort(got)
		return strings.Join(got, " ")
	}
	if got := ids("", "?new=1"); got != "" {
		t.Errorf("before any import finished: %q", got)
	}
	for _, code := range []string{"30MS", "30MM"} {
		if err := s.st.MarkImported(ctx, code, now.Add(-30*day)); err != nil {
			t.Fatal(err)
		}
	}
	for _, cookie := range []string{"", s.login("rei")} {
		for query, want := range map[string]string{
			"": "mm-new ms-new", "?new=1": "mm-new ms-new", "?new=1&series=30MS": "ms-new",
			"?new=1&series=30MP": "", "?new=1&q=mm": "mm-new", "?new=1&marked=1": "",
		} {
			if got := ids(cookie, query); got != want {
				t.Errorf("%q: %q, want %q", query, got, want)
			}
		}
	}
}

func TestCollectionsCarryCovers(t *testing.T) {
	s := newSite(t, nil)
	if _, err := s.st.SeedCollections(context.Background()); err != nil {
		t.Fatal(err)
	}
	var cols []struct {
		Code   string
		Covers []string
	}
	w := s.do("", "GET", "/api/collections", "")
	if err := json.Unmarshal(w.Body.Bytes(), &cols); err != nil {
		t.Fatal(err)
	}
	for _, c := range cols {
		if c.Covers == nil {
			t.Errorf("%s: covers is null", c.Code)
		}
		if c.Code == "30MS" && (len(c.Covers) != 1 || !strings.HasPrefix(c.Covers[0], "/photos/01_1.jpg?v=")) {
			t.Errorf("30MS: %v", c.Covers)
		}
	}
	if len(cols) == 0 {
		t.Error("no collections")
	}
}
