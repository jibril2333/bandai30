package api

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rei/bandai30/internal/store"
)

// getThumb requests a thumbnail through the handler and decodes the result as
// JPEG. Falling back to the original would fail the decode, which matters:
// serveThumb hides a failed generation by serving the original with a 200.
func getThumb(t *testing.T, dir, name string) image.Image {
	t.Helper()
	s := &Server{PhotosDir: dir}
	r := httptest.NewRequest(http.MethodGet, "/photos/thumb/"+name, nil)
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	s.serveThumb(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: status %d", name, w.Code)
	}
	img, err := jpeg.Decode(w.Body)
	if err != nil {
		t.Fatalf("%s: response is not a generated JPEG: %v", name, err)
	}
	return img
}

// transparent.webp is 600x300: the left half opaque red, the right half fully
// transparent.
func TestThumbWebP(t *testing.T) {
	src, err := os.ReadFile("testdata/transparent.webp")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.webp"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	img := getThumb(t, dir, "a.webp")
	if b := img.Bounds(); b.Dx() != 420 || b.Dy() != 210 {
		t.Errorf("size = %dx%d, want 420x210", b.Dx(), b.Dy())
	}
	at := func(x int) color.RGBA { return color.RGBAModel.Convert(img.At(x, 105)).(color.RGBA) }
	if c := at(60); c.R < 180 || c.G > 70 || c.B > 70 {
		t.Errorf("opaque half = %v, want red", c)
	}
	if c := at(360); c.R < 245 || c.G < 245 || c.B < 245 {
		t.Errorf("transparent half = %v, want white", c)
	}
}

// Covers get their thumbnails ahead of the first request, and again when the
// photo behind one is replaced. Gallery shots and uploads do not.
func TestPrepareThumbs(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "bandai30.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, dir := context.Background(), t.TempDir()
	write := func(name string, side int, at time.Time) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := jpeg.Encode(f, image.NewRGBA(image.Rect(0, 0, side, side)), nil); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f.Name(), at, at); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	write("01_1_1.jpg", 900, old)
	write("01_1_2.jpg", 900, old) // gallery only
	write("01_2_1.jpg", 300, old) // small enough to be its own thumbnail
	if err := os.WriteFile(filepath.Join(dir, "01_3_1.jpg"), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	for id, url := range map[string]string{
		"01_1": "/photos/01_1_1.jpg?v=1787730436", "01_2": "/photos/01_2_1.jpg", "01_3": "/photos/01_3_1.jpg",
		"01_4": "/photos/gone.jpg", "01_5": "", "01_6": "https://example.com/a.jpg", "01_7": "/photos/../bandai30.db",
	} {
		if err := st.UpsertCatalog(ctx, &store.Item{ID: id, Series: "30MS", Name: id, PhotoURL: url}); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{Store: st, PhotosDir: dir}
	thumbs := func() string {
		t.Helper()
		s.PrepareThumbs(ctx)
		es, err := os.ReadDir(filepath.Join(dir, thumbDir))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range es {
			names = append(names, e.Name())
		}
		return strings.Join(names, " ")
	}
	made := func() time.Time {
		t.Helper()
		fi, err := os.Stat(filepath.Join(dir, thumbDir, "01_1_1.jpg.jpg"))
		if err != nil {
			t.Fatal(err)
		}
		return fi.ModTime()
	}

	if got := thumbs(); got != "01_1_1.jpg.jpg" {
		t.Fatalf("thumbnails = %q", got)
	}
	first := made()
	if thumbs(); !made().Equal(first) {
		t.Error("an up-to-date thumbnail was generated again")
	}
	write("01_1_1.jpg", 800, first.Add(time.Millisecond))
	time.Sleep(20 * time.Millisecond)
	if thumbs(); !made().After(first) {
		t.Error("the thumbnail of a replaced cover was kept")
	}

	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := os.RemoveAll(filepath.Join(dir, thumbDir)); err != nil {
		t.Fatal(err)
	}
	s.PrepareThumbs(stopped)
	if _, err := os.Stat(filepath.Join(dir, thumbDir)); !os.IsNotExist(err) {
		t.Error("kept working after shutdown")
	}
}
