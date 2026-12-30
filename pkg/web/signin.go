package web

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/alex0ptr/aigude/pkg/signin"
)

// SignIn turns on issuing and checking the Sign-in Cookie.
type SignIn struct {
	// Secret is the shared secret a proxy sends in X-Aigude-Sign-In-Secret.
	Secret string
	// Signer signs and checks the token of the cookie.
	Signer *signin.Signer
}

// issueSignInCookie attaches the Sign-in Cookie to the answer when the request carries the shared secret and a known,
// non-demo User. It runs for every request except the check endpoint, so the cookie comes with the answer whatever
// its status.
func (h *Handler) issueSignInCookie(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/auth" {
		return
	}
	secrets := r.Header.Values(signin.SecretHeader)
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
	token, err := h.signIn.Signer.Issue(userID)
	if err != nil {
		slog.Error("Signing the Sign-in Cookie failed")
		return
	}
	http.SetCookie(w, signin.Cookie(token))
}

// auth answers the check of the Sign-in Cookie that a proxy runs before a request. A valid cookie gets 200 with the
// User Id in X-Aigude-User. A request without the cookie gets 401 and keeps its cookies. A present invalid cookie is
// deleted and refused without a reason: a GET is sent to the address the proxy forwards to, every other method gets
// 401.
func (h *Handler) auth(w http.ResponseWriter, r *http.Request) {
	if !sendsSignInCookie(r) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if cookie, err := r.Cookie(signin.CookieName); err == nil {
		if userID, err := h.signIn.Signer.Check(cookie.Value); err == nil {
			if user, ok := h.source.Snapshot().User(userID); ok && user.ID != demoUserID {
				w.Header().Set(userHeader, user.ID)
				w.WriteHeader(http.StatusOK)
				return
			}
		}
	}
	http.SetCookie(w, signin.DeletedCookie())
	if originalMethod(r) != http.MethodGet {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	location, ok := forwardedLocation(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
}

// sendsSignInCookie tells whether the Cookie header names the Sign-in Cookie, whatever its value. The proxy picks the
// cookie route by the name alone, so a value that net/http drops as unreadable counts as present and gets deleted.
func sendsSignInCookie(r *http.Request) bool {
	for _, header := range r.Header.Values("Cookie") {
		for pair := range strings.SplitSeq(header, ";") {
			if strings.HasPrefix(strings.TrimSpace(pair), signin.CookieName+"=") {
				return true
			}
		}
	}
	return false
}

// originalMethod returns the method of the request the proxy received: X-Forwarded-Method when set, otherwise the
// request method.
func originalMethod(r *http.Request) string {
	if method := r.Header.Get("X-Forwarded-Method"); method != "" {
		return method
	}
	return r.Method
}

// forwardedLocation builds the absolute address the browser is sent to after a refused Sign-in Cookie, from the
// headers of the proxy. Only an http or https address with a host and an absolute path is accepted.
func forwardedLocation(r *http.Request) (string, bool) {
	proto := r.Header.Get("X-Forwarded-Proto")
	if proto != "http" && proto != "https" {
		return "", false
	}
	host := r.Header.Get("X-Forwarded-Host")
	uri := r.Header.Get("X-Forwarded-Uri")
	if host == "" || !strings.HasPrefix(uri, "/") {
		return "", false
	}
	return proto + "://" + host + uri, true
}
