package api

import (
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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
