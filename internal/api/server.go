// Package api wires up the HTTP server: routes, middleware, embedded SPA.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/rei/bandai30/internal/auth"
	"github.com/rei/bandai30/internal/scrape"
	"github.com/rei/bandai30/internal/store"
)

type Server struct {
	Store     *store.Store
	Scraper   *scrape.Client
	PhotosDir string
	WebFS     fs.FS           // embedded SPA (web/*)
	NoAuth    *store.User     // when set, login is off and every request is this account
	BaseCtx   context.Context // process lifetime; outlives any single request
	Version   string          // commit this binary was built from; reported by /api/health

	verOnce  sync.Once
	assetVer string

	throttle *auth.Throttle
	passkeys *auth.Passkeys
}

// assetVersion is a short hash of the embedded UI files. It changes on every
// rebuild that touches the UI, and is appended to app.js/styles.css URLs so
// CDN/browser caches are busted automatically.
func (s *Server) assetVersion() string {
	s.verOnce.Do(func() {
		h := sha256.New()
		for _, f := range []string{"index.html", "app.js", "styles.css"} {
			if b, err := fs.ReadFile(s.WebFS, f); err == nil {
				h.Write(b)
			}
		}
		s.assetVer = hex.EncodeToString(h.Sum(nil))[:10]
	})
	return s.assetVer
}

// Handler returns the root http.Handler with all routes registered.
//
// Every route is in one of four groups. Looking at the catalogue is public;
// what an account recorded is only ever read and written as that account;
// running the site is for administrators.
func (s *Server) Handler() http.Handler {
	s.throttle = auth.NewThrottle()
	s.passkeys = auth.NewPasskeys(s.Store)

	mux := http.NewServeMux()
	public := func(route string, h http.HandlerFunc) { mux.Handle(route, h) }
	user := func(route string, h http.HandlerFunc) { mux.Handle(route, auth.RequireUser(h)) }
	admin := func(route string, h http.HandlerFunc) { mux.Handle(route, auth.RequireAdmin(h)) }
	// Accounts themselves. With login off there are none to manage, and the
	// stand-in user has no row for a password or a passkey to hang on.
	login := func(h http.HandlerFunc) http.HandlerFunc {
		if s.NoAuth != nil {
			return func(w http.ResponseWriter, r *http.Request) {
				writeErr(w, http.StatusNotFound, "此站点未启用登录")
			}
		}
		return h
	}

	public("GET /api/health", s.health)
	public("GET /api/auth/me", s.handleMe)
	public("POST /api/auth/login", login(s.handleLogin))
	public("POST /api/auth/logout", login(s.handleLogout))
	public("POST /api/auth/register", login(s.handleRegister))
	public("POST /api/auth/passkey/begin", login(s.beginPasskeyLogin))
	public("POST /api/auth/passkey/finish", login(s.finishPasskeyLogin))

	// The catalogue. Signed in, these carry that account's marks as well.
	public("GET /api/items", s.listItems)
	public("GET /api/items/{id}", s.getItem)
	public("GET /api/collections", s.listCollections)
	public("GET /api/stats", s.statsHandler)
	public("GET /api/categories", s.categoriesHandler)
	public("GET /api/franchises", s.franchisesHandler)
	// Uploads share these two routes and are refused to all but their owner;
	// see photoAllowed. thumb.go explains the downscaled copies.
	public("GET /photos/{name}", s.servePhoto)
	public("GET /photos/thumb/{name}", s.serveThumb)

	user("PUT /api/items/{id}", s.updateItem)
	user("POST /api/upload", s.uploadPhoto)
	user("GET /api/items/{id}/photos", s.listUserPhotos)
	user("POST /api/items/{id}/photos", s.addUserPhoto)
	user("DELETE /api/items/{id}/photos/{photoID}", s.deleteUserPhoto)
	user("GET /api/export", s.exportJSON)
	user("PUT /api/account/password", login(s.changePassword))
	user("GET /api/account/passkeys", login(s.listPasskeys))
	user("POST /api/account/passkeys/begin", login(s.beginPasskeyRegister))
	user("POST /api/account/passkeys/finish", login(s.finishPasskeyRegister))
	user("DELETE /api/account/passkeys/{id}", login(s.deletePasskey))

	admin("POST /api/items", s.createItem)
	admin("DELETE /api/items/{id}", s.deleteItem)
	admin("POST /api/import", s.importJSON)
	admin("POST /api/scrape", s.startScrape)
	admin("POST /api/scrape/{slug}", s.startScrape)
	admin("GET /api/scrape/status", s.scrapeStatus)
	admin("POST /api/franchises/refresh", s.retagFranchises)
	admin("GET /api/settings", s.getSettings)
	admin("PUT /api/settings", s.putSettings)
	admin("POST /api/settings/ntfy-test", s.testNtfy)
	admin("GET /api/backups", s.listBackups)
	admin("POST /api/backups", s.runBackup)
	admin("GET /api/backups/{name}", s.downloadBackup)
	admin("GET /api/invites", login(s.listInvites))
	admin("POST /api/invites", login(s.createInvite))
	admin("DELETE /api/invites/{code}", login(s.deleteInvite))

	// SPA: fall back to index.html for any unknown GET so hash routes work.
	mux.HandleFunc("/", s.serveSPA)

	// A state-changing request sent by another site's page is refused outright,
	// on top of the session cookie being SameSite=Lax.
	h := http.NewCrossOriginProtection().Handler(mux)
	if s.NoAuth != nil {
		return auth.FixedUser(s.NoAuth, h)
	}
	return auth.Middleware(s.Store, h)
}

func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	// Strip leading slash to look up in the embedded FS.
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	if _, err := fs.Stat(s.WebFS, name); err != nil {
		// Unknown path → return index.html (SPA hash routing handles the rest).
		name = "index.html"
	}
	if name == "index.html" {
		s.serveIndex(w)
		return
	}
	// Versioned assets (app.js?v=…) can be cached hard; the version query busts
	// CDN/browser caches whenever the UI changes.
	if r.URL.RawQuery != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeFileFS(w, r, s.WebFS, name)
}

// serveIndex returns index.html with versioned asset URLs and a no-store header,
// so the CDN never serves a stale shell that points at old JS/CSS.
func (s *Server) serveIndex(w http.ResponseWriter) {
	b, err := fs.ReadFile(s.WebFS, "index.html")
	if err != nil {
		http.Error(w, "index missing", http.StatusInternalServerError)
		return
	}
	ver := s.assetVersion()
	html := strings.ReplaceAll(string(b), `"/app.js"`, `"/app.js?v=`+ver+`"`)
	html = strings.ReplaceAll(html, `"/styles.css"`, `"/styles.css?v=`+ver+`"`)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, html)
}

// photoAllowed reports whether this request may have a file from photos/, and
// sets how it may be cached. The catalogue's pictures are for everyone; an
// upload exists only for the account that made it, and answers everyone else
// as if it were not there.
func (s *Server) photoAllowed(w http.ResponseWriter, r *http.Request, name string) bool {
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	w.Header().Set("Cache-Control", "no-cache")
	if !strings.HasPrefix(name, store.UploadPrefix) {
		return true
	}
	// private: a CDN in front must not keep a copy to hand to the next caller.
	w.Header().Set("Cache-Control", "private, no-cache")
	owner, err := s.Store.UploadOwner(ctxOf(r), name)
	return err == nil && owner != "" && owner == auth.CurrentUser(r)
}

func (s *Server) servePhoto(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !s.photoAllowed(w, r, name) {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(s.PhotosDir, name)
	fi, err := os.Stat(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	allowCaching(w, r, name, fi)
	http.ServeFile(w, r, path)
}

// A catalogue photo keeps its name when its contents change: a placeholder
// cover is replaced in place once Bandai publishes the real shot. So the URLs
// the API hands out carry the version of the file behind them, and a request
// for the current version may be kept for good, by the browser and by a CDN in
// front. Any other request has to be revalidated ("no-cache", set by
// photoAllowed), or the old picture would outlive its replacement.
func allowCaching(w http.ResponseWriter, r *http.Request, name string, fi os.FileInfo) {
	if !strings.HasPrefix(name, store.UploadPrefix) && r.URL.Query().Get("v") == photoVersion(fi) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
}

func photoVersion(fi os.FileInfo) string {
	return strconv.FormatInt(fi.ModTime().UnixMilli(), 36)
}

// versioned returns a catalogue photo's URL with the version of its file.
// Uploads and pictures hosted elsewhere are returned as they are.
func (s *Server) versioned(url string) string {
	name := catalogFile(url)
	if name == "" {
		return url
	}
	fi, err := os.Stat(filepath.Join(s.PhotosDir, name))
	if err != nil {
		return unversioned(url)
	}
	return unversioned(url) + "?v=" + photoVersion(fi)
}

func unversioned(url string) string {
	base, _, _ := strings.Cut(url, "?")
	return base
}

// catalogFile returns the name of the file behind a catalogue photo's URL, ""
// if the URL is not one.
func catalogFile(url string) string {
	name := strings.TrimPrefix(unversioned(url), "/photos/")
	if !store.CatalogPhoto(url) || strings.ContainsAny(name, `/\`) {
		return ""
	}
	return name
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// Most answers depend on who is asking.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// ctxOf is shorthand: returns the request context. Kept so handlers stay terse.
func ctxOf(r *http.Request) context.Context { return r.Context() }
