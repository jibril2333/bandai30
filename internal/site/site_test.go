package site

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Each name is spelled one way everywhere.
func TestNamesAgree(t *testing.T) {
	var m struct {
		Name      string `json:"name"`
		ShortName string `json:"short_name"`
	}
	if err := json.Unmarshal([]byte(read(t, "web/manifest.json")), &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != Name || m.ShortName != ShortName {
		t.Errorf("manifest.json: name %q, short_name %q", m.Name, m.ShortName)
	}

	for _, c := range []struct{ file, want string }{
		{"web/index.html", "<title>" + Name + "</title>"},
		{"web/index.html", `<a href="#/" class="brand">` + Name + "</a>"},
		{"web/index.html", `<meta name="apple-mobile-web-app-title" content="` + ShortName + `">`},
		{"web/app.js", "const SITE_NAME = '" + Name + "';"},
		{"Dockerfile", `homepage.name="` + Name + `"`},
	} {
		if !strings.Contains(read(t, c.file), c.want) {
			t.Errorf("%s: missing %s", c.file, c.want)
		}
	}
}

// One icon: every reference leads to icon.svg or to a PNG rendered from it.
func TestIconsExist(t *testing.T) {
	refs := regexp.MustCompile(`icon(-\d+)?\.(svg|png)`)
	for _, f := range []string{"web/index.html", "web/manifest.json", "Dockerfile"} {
		found := refs.FindAllString(read(t, f), -1)
		if len(found) == 0 {
			t.Errorf("%s names no icon", f)
		}
		for _, name := range found {
			read(t, "web/"+name)
		}
	}
}
