package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/rei/bandai30/internal/site"
	"github.com/rei/bandai30/internal/store"
)

// A passkey ceremony is two round trips: begin hands the browser a random
// challenge, finish checks what the authenticator signed. Passkeys keeps the
// challenge in between.
//
// In memory, not in the database: a challenge lives five minutes, there is one
// process, and all a restart costs is tapping the button again.
type Passkeys struct {
	st *store.Store

	mu      sync.Mutex
	pending map[string]ceremony
}

type ceremony struct {
	user    string // "" while signing in: the credential says who
	data    webauthn.SessionData
	expires time.Time
}

const (
	ceremonyTTL = 5 * time.Minute
	// Anyone may start a sign-in, so the number waiting has to be bounded.
	maxPending = 2000
)

var ErrCeremonyExpired = errors.New("ceremony expired or unknown")

func NewPasskeys(st *store.Store) *Passkeys {
	return &Passkeys{st: st, pending: map[string]ceremony{}}
}

// relyingParty is built per request from the address the browser used, so the
// same build serves localhost and whatever hostname it is published under. The
// browser is what enforces the binding: it will not sign for another site.
func relyingParty(r *http.Request) (*webauthn.WebAuthn, error) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: ceremonyTTL, TimeoutUVD: ceremonyTTL}
	return webauthn.New(&webauthn.Config{
		RPID:          host,
		RPDisplayName: site.Name,
		RPOrigins:     []string{scheme + "://" + r.Host},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			// Sign-in asks for no username, so the credential has to be one
			// the device can find by itself.
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			// "preferred" lets a browser skip the check, and a passkey that
			// was not unlocked by its owner is not worth a password.
			UserVerification: protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
}

// passkeyUser adapts an account to the library.
type passkeyUser struct {
	name  string
	creds []webauthn.Credential
}

// WebAuthnID is what the authenticator files the credential under. A digest
// rather than the name, which can be longer than the 64 bytes allowed.
func (u passkeyUser) WebAuthnID() []byte {
	h := sha256.Sum256([]byte("bandai30:" + u.name))
	return h[:]
}
func (u passkeyUser) WebAuthnName() string                       { return u.name }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.name }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (p *Passkeys) user(ctx context.Context, username string) (passkeyUser, error) {
	u := passkeyUser{name: username}
	list, err := p.st.PasskeysOf(ctx, username)
	if err != nil {
		return u, err
	}
	for _, k := range list {
		var c webauthn.Credential
		if err := json.Unmarshal(k.Credential, &c); err != nil {
			return u, err
		}
		u.creds = append(u.creds, c)
	}
	return u, nil
}

func (p *Passkeys) park(c ceremony) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	oldest, at := "", time.Time{}
	for id, v := range p.pending {
		if now.After(v.expires) {
			delete(p.pending, id)
		} else if oldest == "" || v.expires.Before(at) {
			oldest, at = id, v.expires
		}
	}
	if len(p.pending) >= maxPending {
		delete(p.pending, oldest)
	}
	c.expires = now.Add(ceremonyTTL)
	id := RandomString(16)
	p.pending[id] = c
	return id
}

// claim takes a ceremony out, so a challenge can be answered once.
func (p *Passkeys) claim(id, username string) (webauthn.SessionData, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.pending[id]
	delete(p.pending, id)
	if !ok || c.user != username || time.Now().After(c.expires) {
		return webauthn.SessionData{}, ErrCeremonyExpired
	}
	return c.data, nil
}

func credentialID(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

// BeginRegister starts adding a passkey to username's account.
func (p *Passkeys) BeginRegister(r *http.Request, username string) (id string, options any, err error) {
	rp, err := relyingParty(r)
	if err != nil {
		return "", nil, err
	}
	u, err := p.user(r.Context(), username)
	if err != nil {
		return "", nil, err
	}
	// Named so the device does not offer to enrol a second one.
	have := make([]protocol.CredentialDescriptor, len(u.creds))
	for i := range u.creds {
		have[i] = u.creds[i].Descriptor()
	}
	opts, data, err := rp.BeginRegistration(u, webauthn.WithExclusions(have))
	if err != nil {
		return "", nil, err
	}
	return p.park(ceremony{user: username, data: *data}), opts.Response, nil
}

// FinishRegister stores the credential the browser came back with.
func (p *Passkeys) FinishRegister(r *http.Request, id, username, label string, body io.Reader) error {
	data, err := p.claim(id, username)
	if err != nil {
		return err
	}
	rp, err := relyingParty(r)
	if err != nil {
		return err
	}
	u, err := p.user(r.Context(), username)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBody(body)
	if err != nil {
		return err
	}
	cred, err := rp.CreateCredential(u, data, parsed)
	if err != nil {
		return err
	}
	b, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	if label = strings.TrimSpace(label); label == "" {
		label = "Passkey"
	}
	return p.st.AddPasskey(r.Context(), &store.Passkey{
		ID: credentialID(cred.ID), Username: username, Label: label, Credential: b,
	})
}

// BeginLogin starts a sign-in. Nobody is named: the device offers the accounts
// it has, and the credential it returns says which one was picked.
func (p *Passkeys) BeginLogin(r *http.Request) (id string, options any, err error) {
	rp, err := relyingParty(r)
	if err != nil {
		return "", nil, err
	}
	opts, data, err := rp.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	return p.park(ceremony{data: *data}), opts.Response, nil
}

// FinishLogin returns the username the passkey belongs to.
func (p *Passkeys) FinishLogin(r *http.Request, id string, body io.Reader) (string, error) {
	data, err := p.claim(id, "")
	if err != nil {
		return "", err
	}
	rp, err := relyingParty(r)
	if err != nil {
		return "", err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBody(body)
	if err != nil {
		return "", err
	}
	var username string
	cred, err := rp.ValidateDiscoverableLogin(func(rawID, _ []byte) (webauthn.User, error) {
		k, err := p.st.GetPasskey(r.Context(), credentialID(rawID))
		if err != nil {
			return nil, err
		}
		if k == nil {
			return nil, errors.New("credential is not registered here")
		}
		username = k.Username
		return p.user(r.Context(), username)
	}, data, parsed)
	if err != nil {
		return "", err
	}
	if cred.Authenticator.CloneWarning {
		return "", errors.New("signature counter went backwards: the credential may have been copied")
	}
	b, err := json.Marshal(cred)
	if err != nil {
		return "", err
	}
	return username, p.st.TouchPasskey(r.Context(), credentialID(cred.ID), b)
}
