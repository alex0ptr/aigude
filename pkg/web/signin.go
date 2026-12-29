package web

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/alex0ptr/aigude/business"
	"github.com/golang-jwt/jwt/v5"
)

// The name and headers of the Sign-in Cookie and how long it lasts.
const (
	signInCookieName   = "aigude_sign_in"
	signInSecretHeader = "X-Aigude-Sign-In-Secret"
	signInLifetime     = 90 * 24 * time.Hour
)

// SignIn turns on issuing and checking the Sign-in Cookie.
type SignIn struct {
	// Secret is the shared secret a proxy sends in X-Aigude-Sign-In-Secret.
	Secret string
	// Key signs the JWT of the cookie; it is the Signing Key from the database.
	Key []byte
	// Clock gives the time of issue and checks the expiry.
	Clock business.Clock
}

// issueSignInCookie attaches the Sign-in Cookie to the answer when the request carries the shared secret and a known,
// non-demo User. It runs for every request so the cookie comes with the answer whatever its status.
func (h *Handler) issueSignInCookie(w http.ResponseWriter, r *http.Request) {
	secrets := r.Header.Values(signInSecretHeader)
	if len(secrets) != 1 || h.signIn.Secret == "" ||
		subtle.ConstantTimeCompare([]byte(secrets[0]), []byte(h.signIn.Secret)) != 1 {
		return
	}
	users := r.Header.Values(userHeader)
	if len(users) == 0 {
		return
	}
	userID := users[0]
	if slices.ContainsFunc(users, func(v string) bool { return v != userID }) || userID == demoUserID {
		return
	}
	if _, ok := h.source.Snapshot().User(userID); !ok {
		return
	}
	token, err := h.signIn.issue(userID, h.signIn.Clock.Now())
	if err != nil {
		slog.Error("Signing the Sign-in Cookie failed")
		return
	}
	http.SetCookie(w, signInCookie(token))
}

// issue returns the token of the Sign-in Cookie for the User at the time.
func (s *SignIn) issue(userID string, now time.Time) (string, error) {
	issuedAt := now.UTC()
	claims := jwt.RegisteredClaims{
		Subject:   userID,
		IssuedAt:  jwt.NewNumericDate(issuedAt),
		ExpiresAt: jwt.NewNumericDate(issuedAt.Add(signInLifetime)),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.Key)
}

// check returns the User of a valid Sign-in Cookie. A signature with another algorithm, a missing or past expiry and
// a missing subject are invalid.
func (s *SignIn) check(token string, now time.Time) (string, error) {
	claims := &jwt.RegisteredClaims{}
	parsed, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method %s", t.Method.Alg())
		}
		return s.Key, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil {
		return "", err
	}
	if !parsed.Valid {
		return "", errors.New("invalid token")
	}
	if claims.Subject == "" {
		return "", errors.New("token has no subject")
	}
	return claims.Subject, nil
}

// signInCookie wraps the token into the cookie the browser keeps. It is host-only and only sent over HTTPS.
func signInCookie(token string) *http.Cookie {
	return &http.Cookie{
		Name:     signInCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(signInLifetime / time.Second),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}

// auth answers the check of the Sign-in Cookie that a proxy runs before a request. A valid cookie gets 200 with the
// User Id in X-Aigude-User; anything else gets 401.
func (h *Handler) auth(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(signInCookieName)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	userID, err := h.signIn.check(c.Value, h.signIn.Clock.Now())
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	user, ok := h.source.Snapshot().User(userID)
	if !ok || user.ID == demoUserID {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set(userHeader, user.ID)
	w.WriteHeader(http.StatusOK)
}
