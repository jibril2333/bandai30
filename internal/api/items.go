package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rei/bandai30/internal/auth"
	"github.com/rei/bandai30/internal/store"
)

// newItemWindow is how long an item counts as newly added.
const newItemWindow = 7 * 24 * time.Hour

func (s *Server) listItems(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	me := auth.CurrentUser(r)
	f := store.ItemFilter{
		User:      me,
		Series:    q.Get("series"),
		Category:  q.Get("category"),
		Franchise: q.Get("franchise"),
		Status:    q.Get("status"),
		Marked:    q.Get("marked") == "1",
		Search:    q.Get("q"),
		Limit:     limit,
		Offset:    offset,
	}
	since, err := s.Store.NewSince(ctxOf(r), time.Now().Add(-newItemWindow))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if q.Get("new") == "1" {
		f.Since = since
	}
	items, err := s.Store.ListItems(ctxOf(r), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.Item{}
	}
	// Which of these the account has photographed themselves. One grouped count
	// query for the whole page beats a join that would drag the photo rows
	// along, and the list only needs the number.
	counts, err := s.Store.UserPhotoCounts(ctxOf(r), me)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	type listItem struct {
		store.Item
		MyPhotos int  `json:"myPhotos,omitempty"`
		IsNew    bool `json:"isNew,omitempty"`
	}
	out := make([]listItem, len(items))
	for i, it := range items {
		it.PhotoURL = s.versioned(it.PhotoURL)
		from, ok := since[it.Series]
		out[i] = listItem{Item: it, MyPhotos: counts[it.ID], IsNew: ok && it.CreatedAt > from}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request) {
	id, me := r.PathValue("id"), auth.CurrentUser(r)
	it, err := s.Store.GetItemFor(ctxOf(r), me, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if it == nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	// The detail view shows the whole gallery; the list only ever needs the
	// cover, so this join stays off the /api/items path.
	photos, err := s.Store.ItemPhotos(ctxOf(r), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	mine, err := s.Store.UserPhotos(ctxOf(r), me, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if mine == nil {
		mine = []store.UserPhoto{}
	}
	it.PhotoURL = s.versioned(it.PhotoURL)
	for i, u := range photos {
		photos[i] = s.versioned(u)
	}
	writeJSON(w, http.StatusOK, struct {
		*store.Item
		Photos     []string          `json:"photos"`
		UserPhotos []store.UserPhoto `json:"userPhotos"`
	}{it, photos, mine})
}

// createItem is disabled: the catalog is populated only by scraping official
// sources. Manual item creation is not allowed. (Bulk restore goes through
// /api/import instead.)
func (s *Server) createItem(w http.ResponseWriter, r *http.Request) {
	writeErr(w, http.StatusForbidden, "manual item creation is disabled; items come from official scraping")
}

var statuses = map[string]bool{
	"none": true, "wishlist": true, "ordered": true, "sealed": true, "wip": true, "done": true,
}

// updateItem changes what the account recorded about an item. The official
// fields are not among the things it reads, so nothing sent here can alter
// the catalogue; a field that is absent keeps its value.
func (s *Server) updateItem(w http.ResponseWriter, r *http.Request) {
	id, me := r.PathValue("id"), auth.CurrentUser(r)
	official, err := s.Store.GetItem(ctxOf(r), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if official == nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	var in struct {
		Status   *string `json:"status"`
		NameZh   *string `json:"nameZh"`
		Notes    *string `json:"notes"`
		PhotoURL *string `json:"photoUrl"`
	}
	// Not readJSON: a page still open from before an update may send the whole
	// item back, and refusing it for the fields ignored here helps nobody.
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if in.Status != nil && !statuses[*in.Status] {
		writeErr(w, http.StatusBadRequest, "unknown status: "+*in.Status)
		return
	}
	if in.PhotoURL != nil {
		cover := strings.TrimSpace(*in.PhotoURL)
		if unversioned(cover) == unversioned(official.PhotoURL) {
			// Not a choice of theirs. Recording it as one would freeze it, and
			// miss the real photo that later replaces a placeholder.
			cover = ""
		}
		if !s.coverAllowed(r, cover) {
			writeErr(w, http.StatusBadRequest, "照片须为已上传的图片或 http、https 网址")
			return
		}
		in.PhotoURL = &cover
	}
	if err := s.Store.PatchUserItem(ctxOf(r), me, id, store.UserPatch(in)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	it, err := s.Store.GetItemFor(ctxOf(r), me, id)
	if err != nil || it == nil {
		writeErr(w, http.StatusInternalServerError, "reload after saving failed")
		return
	}
	s.Store.Audit(ctxOf(r), me, "update", id, it.Status)
	it.PhotoURL = s.versioned(it.PhotoURL)
	writeJSON(w, http.StatusOK, it)
}

func (s *Server) coverAllowed(r *http.Request, u string) bool {
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || store.CatalogPhoto(u) {
		return true
	}
	return s.ownsUpload(r, u)
}

// ownsUpload reports whether u is a file this account uploaded.
func (s *Server) ownsUpload(r *http.Request, u string) bool {
	name, ok := strings.CutPrefix(u, "/photos/")
	if !ok || !strings.HasPrefix(name, store.UploadPrefix) {
		return false
	}
	owner, err := s.Store.UploadOwner(ctxOf(r), name)
	return err == nil && owner != "" && owner == auth.CurrentUser(r)
}

func (s *Server) deleteItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Store.DeleteItem(ctxOf(r), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(ctxOf(r), auth.CurrentUser(r), "delete", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) listCollections(w http.ResponseWriter, r *http.Request) {
	cols, err := s.Store.ListCollections(ctxOf(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	covers, err := s.Store.Covers(ctxOf(r), time.Now().Format(time.DateOnly), coversPerCollection)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]collectionView, len(cols))
	for i, c := range cols {
		out[i] = collectionView{Collection: c, Covers: []string{}}
		for _, u := range covers[c.Code] {
			out[i].Covers = append(out[i].Covers, s.versioned(u))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// The home page shows this many products on each collection's box.
const coversPerCollection = 3

type collectionView struct {
	store.Collection
	Covers []string `json:"covers"`
}

func (s *Server) statsHandler(w http.ResponseWriter, r *http.Request) {
	counts, err := s.Store.SeriesCounts(ctxOf(r), auth.CurrentUser(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, counts)
}

func (s *Server) franchisesHandler(w http.ResponseWriter, r *http.Request) {
	fr, err := s.Store.FranchisesUsed(ctxOf(r), r.URL.Query().Get("series"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if fr == nil {
		fr = []string{}
	}
	writeJSON(w, http.StatusOK, fr)
}

func (s *Server) categoriesHandler(w http.ResponseWriter, r *http.Request) {
	cats, err := s.Store.CategoriesUsed(ctxOf(r), r.URL.Query().Get("series"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cats == nil {
		cats = []string{}
	}
	writeJSON(w, http.StatusOK, cats)
}
