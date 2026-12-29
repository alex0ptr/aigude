package service_test

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alex0ptr/aigude/pkg/database"
	"github.com/alex0ptr/aigude/pkg/service/servicetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	signInSecret       = "0123456789abcdef0123456789abcdef"
	signInSecretHeader = "X-Aigude-Sign-In-Secret"
	signInCookieName   = "aigude_sign_in"
	signInLifetime     = 90 * 24 * time.Hour
)

// signInHeaders are the request headers a proxy sends to ask for the Sign-in Cookie of a User.
func signInHeaders(userID string) map[string]string {
	return map[string]string{
		signInSecretHeader: signInSecret,
		pinHeader:          userID,
	}
}

// signInCookie returns the Sign-in Cookie of a response, nil when it has none.
func signInCookie(page servicetest.Page) *http.Cookie {
	resp := &http.Response{Header: page.Header}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == signInCookieName {
			return cookie
		}
	}
	return nil
}

// signedIn returns the Sign-in Cookie value issued for a User and leaves the jar empty so the test decides which
// Cookie header a request carries.
func signedIn(t *testing.T, h *servicetest.Harness, userID string) string {
	t.Helper()
	page := h.GetWithHeaders(t, "/", signInHeaders(userID))
	cookie := signInCookie(page)
	require.NotNil(t, cookie, "status %d", page.Status)
	require.NotEmpty(t, cookie.Value)
	h.ClearCookies(t)
	return cookie.Value
}

// cookieHeader carries the Sign-in Cookie without the Secure attribute of a real browser over HTTPS.
func cookieHeader(value string) map[string]string {
	return map[string]string{"Cookie": signInCookieName + "=" + value}
}

// signInTokenParts decodes the header and claims of a JWT without checking its signature.
func signInTokenParts(t *testing.T, token string) (string, map[string]any) {
	t.Helper()
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3, "a JWT has three parts")
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	require.NoError(t, err)
	var header map[string]any
	require.NoError(t, json.Unmarshal(headerJSON, &header))
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(payloadJSON, &claims))
	return header["alg"].(string), claims
}

func TestSignInCookieIsIssuedToAKnownUserWithTheSharedSecret(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)

	page := h.GetWithHeaders(t, "/", signInHeaders("alex"))

	require.Equal(t, http.StatusOK, page.Status)
	cookie := signInCookie(page)
	require.NotNil(t, cookie)
	assert.True(t, cookie.Secure)
	assert.True(t, cookie.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	assert.Equal(t, "/", cookie.Path)
	assert.Empty(t, cookie.Domain)
	assert.Equal(t, int(signInLifetime/time.Second), cookie.MaxAge)

	alg, claims := signInTokenParts(t, cookie.Value)
	assert.Equal(t, "HS256", alg)
	assert.Equal(t, "alex", claims["sub"])
	iat, ok := claims["iat"].(float64)
	require.True(t, ok)
	exp, ok := claims["exp"].(float64)
	require.True(t, ok)
	assert.Equal(t, h.Clock.Now().Unix(), int64(iat))
	assert.Equal(t, int64(signInLifetime/time.Second), int64(exp-iat))
}

func TestSignInCookieIsIssuedRegardlessOfResponseStatus(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)

	pages := []servicetest.Page{
		h.GetWithHeaders(t, "/", signInHeaders("alex")),
		h.GetWithHeaders(t, "/there-is-no-such-page", signInHeaders("alex")),
		h.SelectUserWithHeaders(t, "bea", signInHeaders("alex")),
	}

	assert.Equal(t, http.StatusOK, pages[0].Status)
	assert.Equal(t, http.StatusNotFound, pages[1].Status)
	assert.Equal(t, http.StatusForbidden, pages[2].Status)
	for _, page := range pages {
		cookie := signInCookie(page)
		require.NotNil(t, cookie, "status %d", page.Status)
		assert.NotEmpty(t, cookie.Value)
	}
}

func TestDemoAndUnknownUsersNeverGetASignInCookie(t *testing.T) {
	h := servicetest.Start(t, append(threeUsers(), servicetest.WithSignInCookie(signInSecret))...)

	tests := map[string]map[string]string{
		"demo":           signInHeaders("demo"),
		"unknown":        signInHeaders("nobody"),
		"empty user":     signInHeaders(""),
		"wrong secret":   {signInSecretHeader: strings.Repeat("x", 32), pinHeader: "alex"},
		"missing secret": {pinHeader: "alex"},
	}
	for name, headers := range tests {
		t.Run(name, func(t *testing.T) {
			page := h.GetWithHeaders(t, "/", headers)

			assert.Nil(t, signInCookie(page), "status %d", page.Status)
		})
	}
}

func TestNoSignInCookieNorAuthWhenTheFeatureIsOff(t *testing.T) {
	h := servicetest.Start(t, twoUsers()...)

	page := h.GetWithHeaders(t, "/", signInHeaders("alex"))
	authGet := h.GetWithHeaders(t, "/auth", cookieHeader("some-cookie"))
	authPost := h.PostWithHeaders(t, "/auth", map[string]string{})

	assert.Nil(t, signInCookie(page))
	assert.Equal(t, http.StatusNotFound, authGet.Status)
	assert.Equal(t, http.StatusNotFound, authPost.Status)
}

func TestAuthAnswersWithTheUserForAValidCookieOnEveryMethod(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)
	token := signedIn(t, h, "alex")

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		page := h.Send(t, method, "/auth", cookieHeader(token), nil)

		assert.Equal(t, http.StatusOK, page.Status, method)
		assert.Equal(t, "alex", page.Header.Get(pinHeader), method)
		assert.Nil(t, signInCookie(page), "auth answers the check and never extends the cookie")
	}
}

func TestAuthRefusesWithoutAValidCookieAndIgnoresTheUserHeader(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)
	token := signedIn(t, h, "alex")

	missing := h.GetWithHeaders(t, "/auth", map[string]string{pinHeader: "alex"})
	garbage := h.GetWithHeaders(t, "/auth", map[string]string{"Cookie": signInCookieName + "=not-a-jwt"})
	ignored := h.GetWithHeaders(t, "/auth", map[string]string{pinHeader: "bea", "Cookie": signInCookieName + "=" + token})

	assert.Equal(t, http.StatusUnauthorized, missing.Status)
	assert.Empty(t, missing.Header.Get(pinHeader))
	assert.Equal(t, http.StatusUnauthorized, garbage.Status)
	assert.Empty(t, garbage.Header.Get(pinHeader))
	assert.Equal(t, http.StatusUnauthorized, h.Send(t, http.MethodPost, "/auth", map[string]string{pinHeader: "alex"}, nil).Status)
	assert.Equal(t, http.StatusOK, ignored.Status)
	assert.Equal(t, "alex", ignored.Header.Get(pinHeader), "the cookie names the User, not the request header")
}

func TestASignInCookieStaysValidAfterReopeningTheDatabaseAndExpiresAfter90Days(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)
	token := signedIn(t, h, "alex")
	issued := h.Clock.Now()

	h.Stop(t)
	h.Restart(t)
	h.Clock.Advance(10 * 24 * time.Hour)

	afterRestart := h.GetWithHeaders(t, "/auth", cookieHeader(token))
	h.Clock.Advance(issued.Add(signInLifetime).Add(time.Second).Sub(h.Clock.Now()))
	expired := h.GetWithHeaders(t, "/auth", cookieHeader(token))

	assert.Equal(t, http.StatusOK, afterRestart.Status, "the Signing Key comes from the database")
	assert.Equal(t, "alex", afterRestart.Header.Get(pinHeader))
	assert.Nil(t, signInCookie(afterRestart))
	assert.Equal(t, http.StatusUnauthorized, expired.Status)
}

func TestSignInSecretsNeverAppearInTheLogs(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)
	token := signedIn(t, h, "alex")
	h.GetWithHeaders(t, "/auth", cookieHeader(token))
	h.GetWithHeaders(t, "/", signInHeaders("nobody"))

	db, err := database.Open(h.Settings.DataDir)
	require.NoError(t, err)
	key, err := db.SigningKey()
	require.NoError(t, err)
	require.NoError(t, db.Close())

	logs := strings.Join(h.Logs.Lines(), "\n")
	require.NotEmpty(t, logs)
	assert.NotContains(t, logs, signInSecret)
	assert.NotContains(t, logs, token)
	assert.NotContains(t, logs, string(key))
	assert.NotContains(t, logs, hex.EncodeToString(key))
}
