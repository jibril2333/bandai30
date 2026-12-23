// Package site holds what the site is called.
//
// The full name goes wherever there is room for it; the short one is the label
// under a home-screen icon, which a phone cuts off after a dozen letters. The
// files below web/ and the Dockerfile cannot import these, so site_test.go
// checks that they agree.
package site

const (
	Name      = "Bandai 收藏"
	ShortName = "Bandai"
)
