package api

import (
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"time"

	"github.com/rei/bandai30/internal/auth"
	"github.com/rei/bandai30/internal/store"
)

// handleMe says who is asking. A visitor is an ordinary answer, not an error:
// the catalogue is open to them.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := auth.User(r)
	if u == nil {
		u = &store.User{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username": u.Username, "admin": u.IsAdmin, "noAuth": s.NoAuth != nil,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	name := auth.NormalizeUsername(body.Username)
	if name == "" || body.Password == "" {
		writeErr(w, http.StatusBadRequest, "请输入用户名和密码")
		return
	}
	keys := []string{"user:" + name, "addr:" + auth.ClientAddress(r)}
	if !s.admit(w, keys...) {
		return
	}
	u, err := s.Store.GetUser(ctxOf(r), name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !auth.CheckPassword(u, body.Password) {
		// Which of the two was wrong is not something the form should say.
		writeErr(w, http.StatusUnauthorized, "用户名或密码不正确")
		return
	}
	s.throttle.Succeed(keys...)
	s.signIn(w, r, u.Username, "login")
}

// admit counts an attempt at guessing something and answers 429 when there
// have been too many.
func (s *Server) admit(w http.ResponseWriter, keys ...string) bool {
	wait := s.throttle.Begin(keys...)
	if wait == 0 {
		return true
	}
	w.Header().Set("Retry-After", itoa(int(wait/time.Second)+1))
	writeErr(w, http.StatusTooManyRequests,
		fmt.Sprintf("尝试次数过多，请 %d 分钟后再试", int(math.Ceil(wait.Minutes()))))
	return false
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request, username, how string) {
	if err := auth.IssueSession(ctxOf(r), s.Store, w, r, username); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(ctxOf(r), username, how, "", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	auth.RevokeSession(ctxOf(r), s.Store, w, r)
	if user := auth.CurrentUser(r); user != "" {
		s.Store.Audit(ctxOf(r), user, "logout", "", "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Invite   string `json:"invite"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	name := auth.NormalizeUsername(body.Username)
	if !auth.ValidUsername(name) {
		writeErr(w, http.StatusBadRequest, "用户名为 2–32 位文字、数字或 . _ -")
		return
	}
	if !auth.ValidPassword(body.Password) {
		writeErr(w, http.StatusBadRequest, "密码至少 8 位，最长 72 字节")
		return
	}
	// Before hashing: without a real code this must not cost any CPU.
	if ok, err := s.Store.InviteUsable(ctxOf(r), body.Invite); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	} else if !ok {
		writeErr(w, http.StatusBadRequest, "邀请码无效或已被使用")
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	switch err := s.Store.Register(ctxOf(r), body.Invite, name, hash); {
	case errors.Is(err, store.ErrUsernameTaken):
		writeErr(w, http.StatusConflict, "用户名已被使用")
	case errors.Is(err, store.ErrInviteInvalid):
		writeErr(w, http.StatusBadRequest, "邀请码无效或已被使用")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		s.signIn(w, r, name, "register")
	}
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Current string `json:"current"`
		Next    string `json:"next"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !auth.ValidPassword(body.Next) {
		writeErr(w, http.StatusBadRequest, "密码至少 8 位，最长 72 字节")
		return
	}
	u := auth.User(r)
	key := "change:" + u.Username
	if !s.admit(w, key) {
		return
	}
	if !auth.CheckPassword(u, body.Current) {
		writeErr(w, http.StatusBadRequest, "当前密码不正确")
		return
	}
	s.throttle.Succeed(key)
	hash, err := auth.HashPassword(body.Next)
	if err == nil {
		err = s.Store.SetPassword(ctxOf(r), u.Username, hash, auth.SessionToken(r))
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(ctxOf(r), u.Username, "password", "", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Passkeys ---

// passkeyRefused answers a ceremony that failed. The reason goes to the log as
// well: otherwise only the person at that browser ever sees it. Not logged:
// the credential, the challenge, or anything else that could be replayed.
func passkeyRefused(w http.ResponseWriter, r *http.Request, what string, err error) {
	log.Printf("passkey %s refused: %v · host=%s · ua=%s", what, err, r.Host, r.UserAgent())
	msg := "Passkey 验证失败"
	if errors.Is(err, auth.ErrCeremonyExpired) {
		msg = "已超时"
	}
	writeErr(w, http.StatusBadRequest, msg)
}

const maxCredentialBody = 64 << 10

func (s *Server) beginPasskeyLogin(w http.ResponseWriter, r *http.Request) {
	id, options, err := s.passkeys.BeginLogin(r)
	if err != nil {
		passkeyRefused(w, r, "login", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "options": options})
}

func (s *Server) finishPasskeyLogin(w http.ResponseWriter, r *http.Request) {
	name, err := s.passkeys.FinishLogin(r, r.URL.Query().Get("id"), http.MaxBytesReader(w, r.Body, maxCredentialBody))
	if err != nil {
		passkeyRefused(w, r, "login", err)
		return
	}
	s.signIn(w, r, name, "login-passkey")
}

func (s *Server) listPasskeys(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.PasskeysOf(ctxOf(r), auth.CurrentUser(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) beginPasskeyRegister(w http.ResponseWriter, r *http.Request) {
	id, options, err := s.passkeys.BeginRegister(r, auth.CurrentUser(r))
	if err != nil {
		passkeyRefused(w, r, "register", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "options": options})
}

func (s *Server) finishPasskeyRegister(w http.ResponseWriter, r *http.Request) {
	q, me := r.URL.Query(), auth.CurrentUser(r)
	label := []rune(q.Get("label"))
	label = label[:min(len(label), 40)]
	if err := s.passkeys.FinishRegister(r, q.Get("id"), me, string(label), http.MaxBytesReader(w, r.Body, maxCredentialBody)); err != nil {
		passkeyRefused(w, r, "register", err)
		return
	}
	s.Store.Audit(ctxOf(r), me, "passkey-add", "", string(label))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request) {
	me := auth.CurrentUser(r)
	gone, err := s.Store.DeletePasskey(ctxOf(r), me, r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !gone {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	s.Store.Audit(ctxOf(r), me, "passkey-del", "", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Invites ---

func (s *Server) listInvites(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListInvites(ctxOf(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createInvite(w http.ResponseWriter, r *http.Request) {
	code := auth.RandomString(12)
	if err := s.Store.CreateInvite(ctxOf(r), code); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Store.Audit(ctxOf(r), auth.CurrentUser(r), "invite", "", "")
	writeJSON(w, http.StatusOK, map[string]string{"code": code})
}

func (s *Server) deleteInvite(w http.ResponseWriter, r *http.Request) {
	gone, err := s.Store.DeleteInvite(ctxOf(r), r.PathValue("code"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !gone {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
