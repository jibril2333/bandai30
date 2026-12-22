package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

type User struct {
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	IsAdmin      bool   `json:"admin"`
	CreatedAt    int64  `json:"createdAt"`
}

func (s *Store) CreateUser(ctx context.Context, username, passwordHash string, admin bool) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO users(username, password_hash, is_admin, created_at) VALUES(?,?,?,?)`,
		username, passwordHash, admin, time.Now().Unix())
	return err
}

const userSelect = `SELECT username, password_hash, is_admin, created_at FROM users`

func (s *Store) oneUser(ctx context.Context, q string, args ...any) (*User, error) {
	var u User
	err := s.DB.QueryRowContext(ctx, q, args...).Scan(&u.Username, &u.PasswordHash, &u.IsAdmin, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUser returns nil when there is no such account.
func (s *Store) GetUser(ctx context.Context, username string) (*User, error) {
	return s.oneUser(ctx, userSelect+` WHERE username=?`, username)
}

// FirstAdmin returns the oldest administrator, or nil when there is none.
func (s *Store) FirstAdmin(ctx context.Context) (*User, error) {
	return s.oneUser(ctx, userSelect+` WHERE is_admin=1 ORDER BY created_at, rowid LIMIT 1`)
}

func (s *Store) UserCount(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// SetPassword replaces an account's password and signs it out everywhere
// except the session named by keepToken ("" = everywhere). Whoever changes a
// password because it leaked expects the other party to be thrown out.
func (s *Store) SetPassword(ctx context.Context, username, passwordHash, keepToken string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE username=?`, passwordHash, username); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE username=? AND token!=?`, username, tokenKey(keepToken)); err != nil {
		return err
	}
	return tx.Commit()
}

// AdoptLocal hands everything recorded while the app ran without login to
// username, and reports how many items that covered. It runs on every start:
// once there is nothing left under LocalUser it does nothing.
func (s *Store) AdoptLocal(ctx context.Context, username string) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// OR IGNORE: where both have a row for an item, the account's own stands.
	res, err := tx.ExecContext(ctx, `UPDATE OR IGNORE user_items SET username=? WHERE username=?`, username, LocalUser)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	for _, table := range []string{"user_photos", "uploads"} {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET username=? WHERE username=?`, username, LocalUser); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

// --- Sessions ---

// tokenKey is what the sessions table stores. The cookie itself is never
// written down, so a database backup does not contain a way to sign in.
func tokenKey(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (s *Store) CreateSession(ctx context.Context, token, username string, expiresAt int64) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sessions(token, username, expires_at, created_at) VALUES(?,?,?,?)`,
		tokenKey(token), username, expiresAt, time.Now().Unix())
	return err
}

// LookupSession resolves a cookie to its account, or nil when the session is
// unknown or expired.
func (s *Store) LookupSession(ctx context.Context, token string) (*User, error) {
	return s.oneUser(ctx, `SELECT u.username, u.password_hash, u.is_admin, u.created_at
		FROM sessions s JOIN users u ON u.username = s.username
		WHERE s.token=? AND s.expires_at >= ?`, tokenKey(token), time.Now().Unix())
}

func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token=?`, tokenKey(token))
	return err
}

func (s *Store) ReapExpiredSessions(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, time.Now().Unix())
	return err
}

// --- Invites ---

type Invite struct {
	Code      string `json:"code"`
	CreatedAt int64  `json:"createdAt"`
	UsedBy    string `json:"usedBy"`
	UsedAt    int64  `json:"usedAt"`
}

func (s *Store) CreateInvite(ctx context.Context, code string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO invites(code, created_at) VALUES(?,?)`, code, time.Now().Unix())
	return err
}

func (s *Store) ListInvites(ctx context.Context) ([]Invite, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT code, created_at, used_by, used_at FROM invites ORDER BY created_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invite{}
	for rows.Next() {
		var v Invite
		if err := rows.Scan(&v.Code, &v.CreatedAt, &v.UsedBy, &v.UsedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// DeleteInvite withdraws an unused code. A used one is the record of who came
// in through it and stays.
func (s *Store) DeleteInvite(ctx context.Context, code string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM invites WHERE code=? AND used_by=''`, code)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

var (
	ErrInviteInvalid = errors.New("invite is unknown or already used")
	ErrUsernameTaken = errors.New("username is taken")
)

// InviteUsable reports whether a code could still be redeemed.
func (s *Store) InviteUsable(ctx context.Context, code string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM invites WHERE code=? AND used_by=''`, code).Scan(&n)
	return n > 0, err
}

// Register creates an account and spends the invite, or does neither.
func (s *Store) Register(ctx context.Context, code, username, passwordHash string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO users(username, password_hash, is_admin, created_at) VALUES(?,?,0,?)`,
		username, passwordHash, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUsernameTaken
	}
	res, err = tx.ExecContext(ctx, `UPDATE invites SET used_by=?, used_at=? WHERE code=? AND used_by=''`, username, now, code)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInviteInvalid
	}
	return tx.Commit()
}

// --- Passkeys ---

type Passkey struct {
	ID         string `json:"id"`
	Username   string `json:"-"`
	Label      string `json:"label"`
	Credential []byte `json:"-"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt int64  `json:"lastUsedAt"`
}

func (s *Store) AddPasskey(ctx context.Context, p *Passkey) error {
	p.CreatedAt = time.Now().Unix()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO passkeys(id, username, label, credential, created_at) VALUES(?,?,?,?,?)`,
		p.ID, p.Username, p.Label, string(p.Credential), p.CreatedAt)
	return err
}

func (s *Store) passkeys(ctx context.Context, where string, arg any) ([]Passkey, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, username, label, credential, created_at, last_used_at FROM passkeys WHERE `+where+` ORDER BY created_at DESC, rowid DESC`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Passkey{}
	for rows.Next() {
		var p Passkey
		if err := rows.Scan(&p.ID, &p.Username, &p.Label, &p.Credential, &p.CreatedAt, &p.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) PasskeysOf(ctx context.Context, username string) ([]Passkey, error) {
	return s.passkeys(ctx, `username=?`, username)
}

// GetPasskey returns nil when the credential was never registered here.
func (s *Store) GetPasskey(ctx context.Context, id string) (*Passkey, error) {
	list, err := s.passkeys(ctx, `id=?`, id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// TouchPasskey stores the credential as it is after a sign-in (its counter
// moves) and when that was.
func (s *Store) TouchPasskey(ctx context.Context, id string, credential []byte) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE passkeys SET credential=?, last_used_at=? WHERE id=?`,
		string(credential), time.Now().Unix(), id)
	return err
}

func (s *Store) DeletePasskey(ctx context.Context, username, id string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM passkeys WHERE id=? AND username=?`, id, username)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
