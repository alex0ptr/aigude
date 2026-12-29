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
	"github.com/golang-jwt/jwt/v5"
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

	tests := []struct{ name, method, forwardedMethod string }{
		{"GET", http.MethodGet, ""},
		{"POST", http.MethodPost, ""},
		{"HEAD", http.MethodHead, ""},
		{"PUT", http.MethodPut, ""},
		{"PATCH", http.MethodPatch, ""},
		{"DELETE", http.MethodDelete, ""},
		{"GET with forwarded POST", http.MethodGet, http.MethodPost},
		{"POST with forwarded GET", http.MethodPost, http.MethodGet},
		{"HEAD with forwarded GET", http.MethodHead, http.MethodGet},
		{"GET with forwarded DELETE", http.MethodGet, http.MethodDelete},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			headers := cookieHeader(token)
			if tc.forwardedMethod != "" {
				headers["X-Forwarded-Method"] = tc.forwardedMethod
			}
			page := h.Send(t, tc.method, "/auth", headers, nil)

			assert.Equal(t, http.StatusOK, page.Status)
			assert.Equal(t, "alex", page.Header.Get(pinHeader))
			assert.Nil(t, signInCookie(page), "auth answers the check and never extends the cookie")
		})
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

// signingKey reads the Signing Key the running service signs its cookies with.
func signingKey(t *testing.T, h *servicetest.Harness) []byte {
	t.Helper()
	db, err := database.Open(h.Settings.DataDir)
	require.NoError(t, err)
	key, err := db.SigningKey()
	require.NoError(t, err)
	require.NoError(t, db.Close())
	return key
}

// tokenWith signs claims with key using method.
func tokenWith(t *testing.T, method jwt.SigningMethod, key any, claims jwt.Claims) string {
	t.Helper()
	token, err := jwt.NewWithClaims(method, claims).SignedString(key)
	require.NoError(t, err)
	return token
}

// signInClaims returns registered claims of a User between the two times.
func signInClaims(subject string, issuedAt, expiresAt time.Time) jwt.RegisteredClaims {
	return jwt.RegisteredClaims{
		Subject:   subject,
		IssuedAt:  jwt.NewNumericDate(issuedAt),
		ExpiresAt: jwt.NewNumericDate(expiresAt),
	}
}

// alteredSignInToken changes one character of the signature of a token.
func alteredSignInToken(t *testing.T, token string) string {
	t.Helper()
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)
	signature := []byte(parts[2])
	if signature[0] == 'A' {
		signature[0] = 'B'
	} else {
		signature[0] = 'A'
	}
	parts[2] = string(signature)
	return strings.Join(parts, ".")
}

// assertEmptyRefusal checks that a refusal says nothing about why: the status, an empty body and no User header.
func assertEmptyRefusal(t *testing.T, page servicetest.Page, wantStatus int) {
	t.Helper()
	assert.Equal(t, wantStatus, page.Status)
	assert.Empty(t, page.Body)
	assert.Empty(t, page.Header.Get(pinHeader))
}

// assertDeletedSignInCookie checks that the answer deletes the Sign-in Cookie with the agreed attributes.
func assertDeletedSignInCookie(t *testing.T, page servicetest.Page) {
	t.Helper()
	resp := &http.Response{Header: page.Header}
	var deleted *http.Cookie
	for _, cookie := range resp.Cookies() {
		if cookie.Name == signInCookieName {
			deleted = cookie
		}
	}
	require.NotNil(t, deleted, "the invalid cookie is deleted")
	assert.Empty(t, deleted.Value)
	assert.Equal(t, "/", deleted.Path)
	assert.Equal(t, -1, deleted.MaxAge)
	assert.True(t, deleted.Secure)
	assert.True(t, deleted.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, deleted.SameSite)
	assert.Empty(t, deleted.Domain)
}

func TestAuthRefusesEveryInvalidCookieAndDeletesIt(t *testing.T) {
	h := servicetest.Start(t, append(threeUsers(), servicetest.WithSignInCookie(signInSecret))...)
	key := signingKey(t, h)
	now := h.Clock.Now()
	valid := signedIn(t, h, "alex")

	bea := signedIn(t, h, "bea")
	servicetest.RemoveUserConfig(t, h.Settings, "a-second-file.toml")
	require.Eventually(t, func() bool {
		return h.GetWithHeaders(t, "/auth", cookieHeader(bea)).Status == http.StatusUnauthorized
	}, 5*time.Second, 20*time.Millisecond, "the Sign-in Cookie of a removed User is refused once the User Config reloads")

	tests := map[string]string{
		"expired":                   tokenWith(t, jwt.SigningMethodHS256, key, signInClaims("alex", now.Add(-2*signInLifetime), now.Add(-time.Hour))),
		"altered":                   alteredSignInToken(t, valid),
		"signed with a foreign key": tokenWith(t, jwt.SigningMethodHS256, []byte(strings.Repeat("f", 32)), signInClaims("alex", now, now.Add(time.Hour))),
		"HS512":                     tokenWith(t, jwt.SigningMethodHS512, key, signInClaims("alex", now, now.Add(time.Hour))),
		"missing exp":               tokenWith(t, jwt.SigningMethodHS256, key, jwt.RegisteredClaims{Subject: "alex", IssuedAt: jwt.NewNumericDate(now)}),
		"malformed":                 "not-a-jwt",
		"unreadable cookie value":   `not"a"cookie`,
		"demo":                      tokenWith(t, jwt.SigningMethodHS256, key, signInClaims("demo", now, now.Add(time.Hour))),
		"removed User":              bea,
	}
	for name, token := range tests {
		t.Run(name, func(t *testing.T) {
			page := h.Send(t, http.MethodGet, "/auth", cookieHeader(token), nil)

			assertEmptyRefusal(t, page, http.StatusUnauthorized)
			assert.Empty(t, page.Header.Get("Location"))
			assertDeletedSignInCookie(t, page)
		})
	}
}

func TestARefusedGetIsSentToTheForwardedAddress(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)

	tests := []struct {
		name, method, forwardedMethod string
		forwarded                     map[string]string
		wantLocation                  string
	}{
		{
			name:         "GET by the request method",
			method:       http.MethodGet,
			forwarded:    map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "aigude.example", "X-Forwarded-Uri": "/episodes/1?page=2"},
			wantLocation: "https://aigude.example/episodes/1?page=2",
		},
		{
			name:            "GET by X-Forwarded-Method",
			method:          http.MethodGet,
			forwardedMethod: http.MethodGet,
			forwarded:       map[string]string{"X-Forwarded-Proto": "http", "X-Forwarded-Host": "aigude.example:8080", "X-Forwarded-Uri": "/"},
			wantLocation:    "http://aigude.example:8080/",
		},
		{
			name:            "POST request judged GET by X-Forwarded-Method",
			method:          http.MethodPost,
			forwardedMethod: http.MethodGet,
			forwarded:       map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "aigude.example", "X-Forwarded-Uri": "/path?x=1"},
			wantLocation:    "https://aigude.example/path?x=1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			headers := cookieHeader("not-a-jwt")
			if tc.forwardedMethod != "" {
				headers["X-Forwarded-Method"] = tc.forwardedMethod
			}
			for name, value := range tc.forwarded {
				headers[name] = value
			}
			page := h.SendWithoutRedirect(t, tc.method, "/auth", headers, nil)

			assertEmptyRefusal(t, page, http.StatusFound)
			assert.Equal(t, tc.wantLocation, page.Header.Get("Location"))
			assertDeletedSignInCookie(t, page)
		})
	}
}

func TestARefusedGetWithoutValidForwardedAddressIsUnauthorized(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)

	tests := map[string]map[string]string{
		"missing proto": {"X-Forwarded-Host": "aigude.example", "X-Forwarded-Uri": "/episodes/1?page=2"},
		"empty proto":   {"X-Forwarded-Proto": "", "X-Forwarded-Host": "aigude.example", "X-Forwarded-Uri": "/episodes/1?page=2"},
		"ftp proto":     {"X-Forwarded-Proto": "ftp", "X-Forwarded-Host": "aigude.example", "X-Forwarded-Uri": "/episodes/1?page=2"},
		"missing host":  {"X-Forwarded-Proto": "https", "X-Forwarded-Uri": "/episodes/1?page=2"},
		"empty host":    {"X-Forwarded-Proto": "https", "X-Forwarded-Host": "", "X-Forwarded-Uri": "/episodes/1?page=2"},
		"missing uri":   {"X-Forwarded-Proto": "https", "X-Forwarded-Host": "aigude.example"},
		"empty uri":     {"X-Forwarded-Proto": "https", "X-Forwarded-Host": "aigude.example", "X-Forwarded-Uri": ""},
		"relative uri":  {"X-Forwarded-Proto": "https", "X-Forwarded-Host": "aigude.example", "X-Forwarded-Uri": "episodes/1"},
	}
	for name, forwarded := range tests {
		t.Run(name, func(t *testing.T) {
			headers := cookieHeader("not-a-jwt")
			for header, value := range forwarded {
				headers[header] = value
			}
			page := h.GetWithHeaders(t, "/auth", headers)

			assertEmptyRefusal(t, page, http.StatusUnauthorized)
			assert.Empty(t, page.Header.Get("Location"))
			assertDeletedSignInCookie(t, page)
		})
	}
}

func TestRefusedMethodsOtherThanGetAnswerUnauthorized(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)

	tests := []struct{ name, method, forwardedMethod string }{
		{"POST by X-Forwarded-Method", http.MethodGet, http.MethodPost},
		{"PUT by X-Forwarded-Method", http.MethodGet, http.MethodPut},
		{"DELETE by X-Forwarded-Method", http.MethodGet, http.MethodDelete},
		{"PATCH by X-Forwarded-Method", http.MethodGet, http.MethodPatch},
		{"HEAD by X-Forwarded-Method", http.MethodGet, http.MethodHead},
		{"POST by the request method", http.MethodPost, ""},
		{"HEAD by the request method", http.MethodHead, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			headers := cookieHeader("not-a-jwt")
			if tc.forwardedMethod != "" {
				headers["X-Forwarded-Method"] = tc.forwardedMethod
			}
			headers["X-Forwarded-Proto"] = "https"
			headers["X-Forwarded-Host"] = "aigude.example"
			headers["X-Forwarded-Uri"] = "/episodes/1?page=2"
			page := h.Send(t, tc.method, "/auth", headers, nil)

			assertEmptyRefusal(t, page, http.StatusUnauthorized)
			assert.Empty(t, page.Header.Get("Location"))
			assertDeletedSignInCookie(t, page)
		})
	}
}

func TestAuthWithoutASignInCookieIsUnauthorizedWithoutDeleting(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			page := h.Send(t, method, "/auth", map[string]string{
				"X-Forwarded-Proto": "https",
				"X-Forwarded-Host":  "aigude.example",
				"X-Forwarded-Uri":   "/episodes/1?page=2",
			}, nil)

			assertEmptyRefusal(t, page, http.StatusUnauthorized)
			assert.Empty(t, page.Header.Get("Set-Cookie"))
			assert.Empty(t, page.Header.Get("Location"))
		})
	}
}

func TestAuthNeverIssuesASignInCookie(t *testing.T) {
	h := servicetest.Start(t, append(twoUsers(), servicetest.WithSignInCookie(signInSecret))...)
	token := signedIn(t, h, "alex")

	missing := h.GetWithHeaders(t, "/auth", signInHeaders("alex"))
	assert.Equal(t, http.StatusUnauthorized, missing.Status)
	assert.Empty(t, missing.Header.Get("Set-Cookie"), "the check endpoint never hands out a Sign-in Cookie")

	headers := signInHeaders("alex")
	headers["Cookie"] = signInCookieName + "=" + token
	valid := h.GetWithHeaders(t, "/auth", headers)
	assert.Equal(t, http.StatusOK, valid.Status)
	assert.Empty(t, valid.Header.Get("Set-Cookie"), "the check endpoint never extends the Sign-in Cookie")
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
	h.SendWithoutRedirect(t, http.MethodGet, "/auth", map[string]string{
		"Cookie":            signInCookieName + "=not-a-jwt",
		"X-Forwarded-Proto": "https",
		"X-Forwarded-Host":  "aigude.example",
		"X-Forwarded-Uri":   "/episodes/1?page=2",
	}, nil)
	h.GetWithHeaders(t, "/auth", map[string]string{signInSecretHeader: signInSecret, pinHeader: "alex"})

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
