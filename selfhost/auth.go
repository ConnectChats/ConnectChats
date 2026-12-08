package main

// The dashboard is for the instance's owner only. Signing in takes the ACCESS_TOKEN; the session is a cookie
// holding its expiry and an HMAC of it under a key derived from ENCRYPTION_SECRET.

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	sessionCookie = "connectchats_session"
	sessionLength = 30 * 24 * time.Hour
)

type Auth struct {
	token string
	key   []byte
}

func NewAuth(token, secret string) (*Auth, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "connectchats/selfhost/session", 32)
	if err != nil {
		return nil, err
	}
	return &Auth{token: token, key: key}, nil
}

func (a *Auth) sign(expiry string) string {
	mac := hmac.New(sha256.New, a.key)
	mac.Write([]byte(expiry))
	return b64.EncodeToString(mac.Sum(nil))
}

func (a *Auth) SignedIn(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	expiry, mac, ok := strings.Cut(c.Value, ".")
	if !ok || !hmac.Equal([]byte(mac), []byte(a.sign(expiry))) {
		return false
	}
	unix, err := strconv.ParseInt(expiry, 10, 64)
	return err == nil && time.Now().Unix() < unix
}

func secure(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	given := strings.TrimSpace(r.PostFormValue("token"))
	if given == "" || subtle.ConstantTimeCompare([]byte(given), []byte(a.token)) != 1 {
		http.Redirect(w, r, "/?error=token", http.StatusSeeOther)
		return
	}
	expiry := strconv.FormatInt(time.Now().Add(sessionLength).Unix(), 10)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: expiry + "." + a.sign(expiry), Path: "/", MaxAge: int(sessionLength.Seconds()),
		HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// Require lets only a signed-in owner through.
func (a *Auth) Require(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.SignedIn(r) {
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}
