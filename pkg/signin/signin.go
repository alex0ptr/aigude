// Package signin owns the Sign-in Cookie: the HS256 JWT that names the signed-in User, the claims it carries and the
// attributes of the cookie that transports it.
package signin

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/alex0ptr/aigude/business"
	"github.com/golang-jwt/jwt/v5"
)

// The name and headers of the Sign-in Cookie and how long it lasts.
const (
	CookieName   = "aigude_sign_in"
	SecretHeader = "X-Aigude-Sign-In-Secret"
	Lifetime     = 90 * 24 * time.Hour
)

// Signer signs and checks the token of the Sign-in Cookie with a Signing Key at the times of a clock.
type Signer struct {
	key   []byte
	clock business.Clock
}

// New creates the Signer of the Sign-in Cookie with the key that signs the token and the clock that dates it.
func New(key []byte, clock business.Clock) *Signer {
	return &Signer{key: key, clock: clock}
}

// Issue returns the token of the Sign-in Cookie for the User at the current time.
func (s *Signer) Issue(userID string) (string, error) {
	issuedAt := s.clock.Now().UTC()
	claims := jwt.RegisteredClaims{
		Subject:   userID,
		IssuedAt:  jwt.NewNumericDate(issuedAt),
		ExpiresAt: jwt.NewNumericDate(issuedAt.Add(Lifetime)),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.key)
}

// Check returns the User of a valid token. A signature with another algorithm or key, a missing or past expiry, a
// missing subject and malformed text are invalid.
func (s *Signer) Check(token string) (string, error) {
	claims := &jwt.RegisteredClaims{}
	parsed, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method %s", t.Method.Alg())
		}
		return s.key, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(func() time.Time { return s.clock.Now() }))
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

// Cookie wraps the token into the cookie the browser keeps. It is host-only and only sent over HTTPS.
func Cookie(token string) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(Lifetime / time.Second),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}

// DeletedCookie tells the browser to drop the Sign-in Cookie, with the same attributes it was set with.
func DeletedCookie() *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}
