package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A photo may be cached for good under the URL the API gives out, and under no
// other: the file behind a name can be replaced.
func TestPhotoCaching(t *testing.T) {
	s := newSite(t, nil)
	ctx := context.Background()
	file := filepath.Join(s.photos, "01_1.jpg")
	if err := s.st.SetPhotoURL(ctx, "01_1", "/photos/01_1.jpg?v=1787730436"); err != nil {
		t.Fatal(err)
	}
	if err := s.st.SetItemPhotos(ctx, "01_1", []string{"/photos/01_1.jpg", "/photos/gone.jpg"}, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	urls := func(cookie string) (cover string, gallery []string) {
		t.Helper()
		var list []struct{ PhotoURL string }
		var one struct {
			PhotoURL string
			Photos   []string
		}
		if err := json.Unmarshal(s.do(cookie, "GET", "/api/items", "").Body.Bytes(), &list); err != nil || len(list) != 1 {
			t.Fatalf("list: %v %v", list, err)
		}
		if err := json.Unmarshal(s.do(cookie, "GET", "/api/items/01_1", "").Body.Bytes(), &one); err != nil {
			t.Fatal(err)
		}
		if list[0].PhotoURL != one.PhotoURL {
			t.Errorf("list says %q, item says %q", list[0].PhotoURL, one.PhotoURL)
		}
		return one.PhotoURL, one.Photos
	}
	caching := func(cookie, url string) string {
		t.Helper()
		w := s.do(cookie, "GET", url, "")
		if w.Code != 200 {
			t.Fatalf("%s: %d", url, w.Code)
		}
		return w.Header().Get("Cache-Control")
	}
	thumb := func(u string) string { return strings.Replace(u, "/photos/", "/photos/thumb/", 1) }
	const forever = "public, max-age=31536000, immutable"

	before, gallery := urls("")
	if !strings.HasPrefix(before, "/photos/01_1.jpg?v=") {
		t.Fatalf("cover = %q, want a version", before)
	}
	// One file, one URL: the browser must not fetch the cover twice.
	if len(gallery) != 2 || gallery[0] != before || gallery[1] != "/photos/gone.jpg" {
		t.Errorf("gallery = %q", gallery)
	}
	if c := caching("", before); c != forever {
		t.Errorf("current version: %q", c)
	}
	for _, u := range []string{"/photos/01_1.jpg", "/photos/01_1.jpg?v=1787730436", thumb("/photos/01_1.jpg?v=x")} {
		if c := caching("", u); c != "no-cache" {
			t.Errorf("%s: %q, want no-cache", u, c)
		}
	}
	// "official" is not an image: the fallback stands in for a thumbnail that
	// may well be generated next time.
	if c := caching("", thumb(before)); c != "no-cache" {
		t.Errorf("fallback for a failed thumbnail: %q", c)
	}

	// Saving the edit form sends the cover back as it was given out.
	rei := s.login("rei")
	if w := s.do(rei, "PUT", "/api/items/01_1", `{"status":"sealed","photoUrl":"`+before+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), before) {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}

	// The file is replaced: a new URL for everyone, the old one is not kept.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range []string{"", rei} {
		if after, _ := urls(cookie); after == before || caching(cookie, after) != forever {
			t.Errorf("after replacement: %q (was %q)", after, before)
		}
	}
	if c := caching("", before); c != "no-cache" {
		t.Errorf("replaced version: %q", c)
	}

	// Uploads never enter a shared cache, whatever the query says.
	up := s.upload(rei)
	fi, err := os.Stat(filepath.Join(s.photos, strings.TrimPrefix(up, "/photos/")))
	if err != nil {
		t.Fatal(err)
	}
	if c := caching(rei, up+"?v="+photoVersion(fi)); c != "private, no-cache" {
		t.Errorf("upload: %q", c)
	}
}
