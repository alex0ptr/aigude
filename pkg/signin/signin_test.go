package signin_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alex0ptr/aigude/pkg/signin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var now = time.Date(2026, time.October, 29, 7, 0, 0, 0, time.UTC)

// fixedClock is a clock that stands at one time.
type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time        { return c.now }
func (c fixedClock) Sleep(_ time.Duration) {}

// signedWith signs claims with key using method.
func signedWith(t *testing.T, method jwt.SigningMethod, key any, claims jwt.Claims) string {
	t.Helper()
	token, err := jwt.NewWithClaims(method, claims).SignedString(key)
	require.NoError(t, err)
	return token
}

// claimsFor returns registered claims for a User that expire at the time.
func claimsFor(subject string, exp time.Time) jwt.RegisteredClaims {
	return jwt.RegisteredClaims{
		Subject:   subject,
		IssuedAt:  jwt.NewNumericDate(now.Add(-time.Hour)),
		ExpiresAt: jwt.NewNumericDate(exp),
	}
}

// altered changes one character of the signature of a token.
func altered(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[2] == "" {
		return token
	}
	signature := []byte(parts[2])
	if signature[0] == 'A' {
		signature[0] = 'B'
	} else {
		signature[0] = 'A'
	}
	parts[2] = string(signature)
	return strings.Join(parts, ".")
}

func TestCheckAcceptsOnlyAValidToken(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	foreignKey := []byte("fedcba9876543210fedcba9876543210")
	signer := signin.New(key, fixedClock{now: now})
	valid, err := signer.Issue("alex")
	require.NoError(t, err)

	tests := map[string]struct {
		token   string
		want    string
		wantErr bool
	}{
		"valid": {
			token: valid,
			want:  "alex",
		},
		"expired": {
			token:   signedWith(t, jwt.SigningMethodHS256, key, claimsFor("alex", now.Add(-time.Second))),
			wantErr: true,
		},
		"altered": {
			token:   altered(valid),
			wantErr: true,
		},
		"signed with a foreign key": {
			token:   signedWith(t, jwt.SigningMethodHS256, foreignKey, claimsFor("alex", now.Add(time.Hour))),
			wantErr: true,
		},
		"HS512": {
			token:   signedWith(t, jwt.SigningMethodHS512, key, claimsFor("alex", now.Add(time.Hour))),
			wantErr: true,
		},
		"missing exp": {
			token: signedWith(t, jwt.SigningMethodHS256, key, jwt.RegisteredClaims{
				Subject:  "alex",
				IssuedAt: jwt.NewNumericDate(now.Add(-time.Hour)),
			}),
			wantErr: true,
		},
		"malformed": {
			token:   "not-a-jwt",
			wantErr: true,
		},
		"missing subject": {
			token:   signedWith(t, jwt.SigningMethodHS256, key, claimsFor("", now.Add(time.Hour))),
			wantErr: true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := signer.Check(tc.token)
			if tc.wantErr {
				assert.Error(t, err)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestIssueSetsTheSubjectAndTheLifetime(t *testing.T) {
	token, err := signin.New([]byte("0123456789abcdef0123456789abcdef"), fixedClock{now: now}).Issue("alex")
	require.NoError(t, err)

	claims := &jwt.RegisteredClaims{}
	parsed, _, err := jwt.NewParser().ParseUnverified(token, claims)
	require.NoError(t, err)
	assert.Equal(t, "HS256", parsed.Method.Alg())
	assert.Equal(t, "alex", claims.Subject)
	require.NotNil(t, claims.IssuedAt)
	require.NotNil(t, claims.ExpiresAt)
	assert.Equal(t, now.Unix(), claims.IssuedAt.Unix())
	assert.Equal(t, now.Add(signin.Lifetime).Unix(), claims.ExpiresAt.Unix())
}

func TestCookieCarriesTheTokenWithTheAgreedAttributes(t *testing.T) {
	cookie := signin.Cookie("token-value")

	assert.Equal(t, "aigude_sign_in", signin.CookieName)
	assert.Equal(t, "aigude_sign_in", cookie.Name)
	assert.Equal(t, "token-value", cookie.Value)
	assert.Equal(t, "/", cookie.Path)
	assert.Equal(t, int(signin.Lifetime/time.Second), cookie.MaxAge)
	assert.True(t, cookie.Secure)
	assert.True(t, cookie.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	assert.Empty(t, cookie.Domain)
}

func TestDeletedCookieDropsTheCookieWithTheSameAttributes(t *testing.T) {
	cookie := signin.DeletedCookie()

	assert.Equal(t, "aigude_sign_in", cookie.Name)
	assert.Empty(t, cookie.Value)
	assert.Equal(t, "/", cookie.Path)
	assert.Equal(t, -1, cookie.MaxAge)
	assert.True(t, cookie.Secure)
	assert.True(t, cookie.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	assert.Empty(t, cookie.Domain)
}
