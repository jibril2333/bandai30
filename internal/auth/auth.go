// Package auth handles accounts: passwords, cookie sessions, passkeys, and the
// limits on guessing at them.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rei/bandai30/internal/store"
	"golang.org/x/crypto/bcrypt"
)

const (
	CookieName      = "bandai30_session"
	SessionDuration = 30 * 24 * time.Hour // 30 days
)

type ctxKey int

const userKey ctxKey = 1

var usernameRE = regexp.MustCompile(`^[\p{L}\p{N}._-]{2,32}$`)

// NormalizeUsername folds a typed name to the form accounts are stored under,
// so "Rei" and "rei " are the same account.
func NormalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ValidUsername reports whether a normalized name may be registered. The name
// that owns records made without login is reserved: an account called that
// would be handed them.
func ValidUsername(s string) bool { return usernameRE.MatchString(s) && s != store.LocalUser }

// ValidPassword reports whether a password is long enough to be worth having
// and short enough for bcrypt, which refuses more than 72 bytes.
func ValidPassword(pw string) bool { return utf8.RuneCountInString(pw) >= 8 && len(pw) <= 72 }

// HashPassword returns a bcrypt hash suitable for storing.
func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}

// decoyHash is compared against when there is no such account, so that a wrong
// name takes as long to refuse as a wrong password.
var decoyHash, _ = bcrypt.GenerateFromPassword([]byte("no such account"), bcrypt.DefaultCost)

// CheckPassword reports whether pw is u's password. A nil u is always refused.
func CheckPassword(u *store.User, pw string) bool {
	hash := decoyHash
	if u != nil {
		hash = []byte(u.PasswordHash)
	}
	return bcrypt.CompareHashAndPassword(hash, []byte(pw)) == nil && u != nil
}

// RandomString returns n bytes of randomness as URL-safe base64.
func RandomString(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails; see crypto/rand
	return base64.RawURLEncoding.EncodeToString(b)
}

// IssueSession creates a session row + sets the cookie. Caller must have already
// established who this is.
func IssueSession(ctx context.Context, st *store.Store, w http.ResponseWriter, r *http.Request, username string) error {
	tok := RandomString(32)
	exp := time.Now().Add(SessionDuration)
	if err := st.CreateSession(ctx, tok, username, exp.Unix()); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    tok,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

// SessionToken returns the request's session cookie, or "".
func SessionToken(r *http.Request) string {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// RevokeSession deletes the session row and clears the cookie.
func RevokeSession(ctx context.Context, st *store.Store, w http.ResponseWriter, r *http.Request) {
	if tok := SessionToken(r); tok != "" {
		_ = st.DeleteSession(ctx, tok)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// User returns the account behind the request, or nil for a visitor.
func User(r *http.Request) *store.User {
	u, _ := r.Context().Value(userKey).(*store.User)
	return u
}

// CurrentUser returns the username behind the request, or "" for a visitor.
func CurrentUser(r *http.Request) string {
	if u := User(r); u != nil {
		return u.Username
	}
	return ""
}

// Middleware resolves the session cookie into an account on the request
// context. It does NOT block visitors — RequireUser does that.
func Middleware(st *store.Store, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok := SessionToken(r); tok != "" {
			if u, err := st.LookupSession(r.Context(), tok); err == nil && u != nil {
				r = withUser(r, u)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// FixedUser puts the same account on every request. Used only when the server
// is started with --no-auth and trust is enforced at the network layer.
func FixedUser(u *store.User, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, withUser(r, u))
	})
}

// RequireUser refuses visitors.
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if User(r) == nil {
			refuse(w, http.StatusUnauthorized, "请先登录")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin refuses everyone but administrators. Accounts are handed to
// friends, so being signed in is not enough to start a scrape or download the
// database.
func RequireAdmin(next http.Handler) http.Handler {
	return RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !User(r).IsAdmin {
			refuse(w, http.StatusForbidden, "需要管理员权限")
			return
		}
		next.ServeHTTP(w, r)
	}))
}

func refuse(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + msg + `"}`))
}

func withUser(r *http.Request, u *store.User) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), userKey, u))
}

// isHTTPS reports whether the original request was HTTPS, honouring X-Forwarded-Proto
// so the app works behind Cloudflare Tunnel / reverse proxies.
func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if xfp := r.Header.Get("X-Forwarded-Proto"); xfp == "https" {
		return true
	}
	return false
}

// EnsureAdmin creates the first administrator when there are no accounts.
//
// Without it a fresh install has no way in: registering needs an invite, and
// only an administrator can issue one. The password is never a fixed default —
// the image is public and these deployments sit on public addresses, where
// admin/admin is the first thing anyone tries. With none configured a random
// one is made up and returned as generated, for the caller to show once.
func EnsureAdmin(ctx context.Context, st *store.Store, username, password string) (created, generated string, err error) {
	n, err := st.UserCount(ctx)
	if err != nil || n > 0 {
		return "", "", err
	}
	username = NormalizeUsername(username)
	if username == "" {
		username = "admin"
	}
	if !ValidUsername(username) {
		return "", "", errors.New("BANDAI30_ADMIN_USER: 2-32 letters, digits, or . _ -")
	}
	if password == "" {
		generated = RandomString(12)
		password = generated
	} else if !ValidPassword(password) {
		return "", "", errors.New("BANDAI30_ADMIN_PASS: at least 8 characters, at most 72 bytes")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return "", "", err
	}
	return username, generated, st.CreateUser(ctx, username, hash, true)
}
