package front

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	sessionCookie  = "shipelle_session"
	stateCookie    = "shipelle_signin_state"
	sessionMaxAge  = 30 * 24 * time.Hour
	refreshBefore  = time.Minute
	refreshShared  = time.Minute
	maxCookieBytes = 4096
	sealInfo       = "shipelle dashboard Session v1"
)

type Session struct {
	Email   string    `json:"e"`
	UserID  string    `json:"u"`
	SID     string    `json:"s"`
	CSRF    string    `json:"c"`
	Refresh string    `json:"r"`
	Expires time.Time `json:"x"`
	Agent   bool      `json:"-"`
}

type refresher interface {
	Refresh(ctx context.Context, refreshToken string) (Identity, error)
}

type refreshed struct {
	sess Session
	at   time.Time
}

type Sessions struct {
	Secure    bool
	Domain    string
	aead      cipher.AEAD
	auth      refresher
	now       func() time.Time
	mu        sync.Mutex
	ended     map[string]time.Time
	refreshMu sync.Mutex
	recent    map[string]refreshed
}

func NewSessions(apiKey string, secure bool, domain string, auth refresher) (*Sessions, error) {
	if apiKey == "" {
		return nil, ErrNoClerkSecret
	}
	key, err := hkdf.Key(sha256.New, []byte(apiKey), nil, sealInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sessions{Secure: secure, Domain: domain, aead: aead, auth: auth, now: time.Now,
		ended: map[string]time.Time{}, recent: map[string]refreshed{}}, nil
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (s *Sessions) cookie(name, value, path string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: path, MaxAge: maxAge, HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteLaxMode}
}

func (s *Sessions) seal(sess Session) (string, error) {
	plain, err := json.Marshal(sess)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+len(plain)+s.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nonce, nonce, plain, []byte(sessionCookie))), nil
}

func (s *Sessions) open(value string) (Session, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return Session{}, false
	}
	n := s.aead.NonceSize()
	plain, err := s.aead.Open(nil, raw[:n], raw[n:], []byte(sessionCookie))
	if err != nil {
		return Session{}, false
	}
	var sess Session
	if json.Unmarshal(plain, &sess) != nil || sess.UserID == "" || sess.Email == "" || sess.CSRF == "" {
		return Session{}, false
	}
	return sess, true
}

func (s *Sessions) write(w http.ResponseWriter, sess Session) error {
	value, err := s.seal(sess)
	if err != nil {
		return err
	}
	c := s.cookie(sessionCookie, value, "/", int(sessionMaxAge.Seconds()))
	if n := len(c.String()); n >= maxCookieBytes {
		return fmt.Errorf("session cookie is %d bytes, over the %d a browser keeps", n, maxCookieBytes)
	}
	http.SetCookie(w, c)
	return nil
}

func (s *Sessions) clear(w http.ResponseWriter) {
	http.SetCookie(w, s.cookie(sessionCookie, "", "/", -1))
}

func endKey(sess Session) string {
	if sess.SID != "" {
		return "sid:" + sess.SID
	}
	return "refresh:" + hashToken(sess.Refresh)
}

func (s *Sessions) Create(w http.ResponseWriter, id Identity) (Session, error) {
	sess := Session{Email: id.Email, UserID: id.UserID, SID: id.SessionID, CSRF: randomToken(32), Refresh: id.RefreshToken, Expires: id.Expires}
	if err := s.write(w, sess); err != nil {
		return Session{}, err
	}
	s.mu.Lock()
	delete(s.ended, endKey(sess))
	s.mu.Unlock()
	return sess, nil
}

func (s *Sessions) Peek(r *http.Request) (Session, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return Session{}, false
	}
	sess, ok := s.open(c.Value)
	if !ok {
		return Session{}, false
	}
	s.mu.Lock()
	_, gone := s.ended[endKey(sess)]
	s.mu.Unlock()
	return sess, !gone
}

func (s *Sessions) Get(w http.ResponseWriter, r *http.Request) (Session, bool) {
	sess, ok := s.Peek(r)
	if !ok {
		if _, err := r.Cookie(sessionCookie); err == nil {
			s.clear(w)
		}
		return Session{}, false
	}
	if s.now().Add(refreshBefore).Before(sess.Expires) {
		return sess, true
	}
	next, err := s.refresh(r.Context(), sess)
	if err == nil {
		err = s.write(w, next)
	}
	if err != nil {
		s.clear(w)
		return Session{}, false
	}
	return next, true
}

var errRefreshRefused = errors.New("refreshed identity is not allowed")

func (s *Sessions) refresh(ctx context.Context, sess Session) (Session, error) {
	if s.auth == nil || sess.Refresh == "" {
		return Session{}, errRefreshRefused
	}
	key := hashToken(sess.Refresh)
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	now := s.now()
	for k, v := range s.recent {
		if now.Sub(v.at) > refreshShared {
			delete(s.recent, k)
		}
	}
	if prev, ok := s.recent[key]; ok {
		return prev.sess, nil
	}
	id, err := s.auth.Refresh(ctx, sess.Refresh)
	if err != nil {
		return Session{}, err
	}
	if id.UserID != sess.UserID || !inDomain(id.Email, s.Domain) || id.RefreshToken == "" {
		return Session{}, errRefreshRefused
	}
	next := Session{Email: id.Email, UserID: id.UserID, SID: id.SessionID, CSRF: sess.CSRF, Refresh: id.RefreshToken, Expires: id.Expires}
	if next.SID == "" {
		next.SID = sess.SID
	}
	s.recent[key] = refreshed{sess: next, at: now}
	return next, nil
}

func (s *Sessions) Delete(w http.ResponseWriter, r *http.Request) {
	if sess, ok := s.Peek(r); ok {
		now := s.now()
		s.mu.Lock()
		for k, until := range s.ended {
			if now.After(until) {
				delete(s.ended, k)
			}
		}
		s.ended[endKey(sess)] = now.Add(sessionMaxAge)
		s.mu.Unlock()
	}
	s.clear(w)
}
