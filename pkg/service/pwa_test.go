package service_test

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/alex0ptr/aigude/pkg/service/servicetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pwaIcon is an icon entry of the web app manifest.
type pwaIcon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose"`
}

// pwaManifest is the web app manifest as the service serves it.
type pwaManifest struct {
	Name            string    `json:"name"`
	ShortName       string    `json:"short_name"`
	Description     string    `json:"description"`
	StartURL        string    `json:"start_url"`
	Scope           string    `json:"scope"`
	Display         string    `json:"display"`
	BackgroundColor string    `json:"background_color"`
	ThemeColor      string    `json:"theme_color"`
	Icons           []pwaIcon `json:"icons"`
}

func TestTheManifestDescribesTheAppAndItsIcons(t *testing.T) {
	h := servicetest.Start(t, twoUsers()...)

	page := h.Get(t, "/manifest.webmanifest")

	assert.Equal(t, http.StatusOK, page.Status)
	assert.Equal(t, "application/manifest+json", page.Header.Get("Content-Type"))
	var got pwaManifest
	require.NoError(t, json.Unmarshal([]byte(page.Body), &got))
	assert.Equal(t, "AI Gude", got.Name)
	assert.Equal(t, "AI Gude", got.ShortName)
	assert.Equal(t, "Your own morning podcast.", got.Description)
	assert.Equal(t, "/", got.StartURL)
	assert.Equal(t, "/", got.Scope)
	assert.Equal(t, "standalone", got.Display)
	assert.Equal(t, "#080a11", got.BackgroundColor)
	assert.Equal(t, "#080a11", got.ThemeColor)
	assert.Equal(t, []pwaIcon{
		{Src: "/static/icons/icon-192.png", Sizes: "192x192", Type: "image/png", Purpose: "any"},
		{Src: "/static/icons/icon-512.png", Sizes: "512x512", Type: "image/png", Purpose: "any"},
		{Src: "/static/icons/icon-maskable-512.png", Sizes: "512x512", Type: "image/png", Purpose: "maskable"},
	}, got.Icons)
}

func TestEveryPageLinksTheManifestHomeScreenMetasAndServiceWorkerScript(t *testing.T) {
	h := servicetest.Start(t, twoUsers()...)
	episode := h.AddEpisode(t, episodeOf("alex", "PWA show", h.Clock.Now()), []byte("a"))

	pages := map[string]servicetest.Page{
		"index":   h.Get(t, "/"),
		"episode": h.Get(t, episodePath(episode.ID)),
		"config":  h.Get(t, "/config"),
	}
	marks := []string{
		`rel="manifest"`,
		`href="/manifest.webmanifest"`,
		`name="theme-color"`,
		`content="#080a11"`,
		`rel="apple-touch-icon"`,
		`href="/static/icons/apple-touch-icon.png"`,
		`name="apple-mobile-web-app-capable"`,
		`content="yes"`,
		`name="apple-mobile-web-app-title"`,
		`name="apple-mobile-web-app-status-bar-style"`,
		`content="default"`,
		`src="/static/pwa.js"`,
	}
	for name, page := range pages {
		assert.Equal(t, http.StatusOK, page.Status, name)
		for _, mark := range marks {
			assert.Contains(t, page.Body, mark, name)
		}
	}
}

// pngSize reads the width and height from the IHDR chunk of a PNG image.
func pngSize(t *testing.T, data []byte) (int, int) {
	t.Helper()
	require.GreaterOrEqual(t, len(data), 24, "truncated PNG")
	assert.Equal(t, "\x89PNG\r\n\x1a\n", string(data[:8]), "PNG signature")
	assert.Equal(t, "IHDR", string(data[12:16]), "first chunk")
	return int(binary.BigEndian.Uint32(data[16:20])), int(binary.BigEndian.Uint32(data[20:24]))
}

func TestEveryIconIsServedAsPNGInItsDeclaredSize(t *testing.T) {
	h := servicetest.Start(t, twoUsers()...)
	manifestPage := h.Get(t, "/manifest.webmanifest")
	var manifest pwaManifest
	require.NoError(t, json.Unmarshal([]byte(manifestPage.Body), &manifest))
	type icon struct {
		path  string
		sizes string
	}
	var icons []icon
	for _, entry := range manifest.Icons {
		icons = append(icons, icon{path: entry.Src, sizes: entry.Sizes})
	}
	home := h.Get(t, "/")
	link := regexp.MustCompile(`<link[^>]*rel="apple-touch-icon"[^>]*>`).FindString(home.Body)
	require.NotEmpty(t, link, "the apple-touch-icon link")
	appleIcon := regexp.MustCompile(`href="([^"]+)"`).FindStringSubmatch(link)
	require.NotNil(t, appleIcon, "the apple-touch-icon address")
	icons = append(icons, icon{path: appleIcon[1], sizes: "180x180"})

	for _, icon := range icons {
		page := h.Get(t, icon.path)
		assert.Equal(t, http.StatusOK, page.Status, icon.path)
		assert.Equal(t, "image/png", page.Header.Get("Content-Type"), icon.path)
		width, height := pngSize(t, []byte(page.Body))
		assert.Equal(t, icon.sizes, fmt.Sprintf("%dx%d", width, height), icon.path)
	}
}

func TestPWAAssetsAreServedInDemoModeAndForAPinnedUser(t *testing.T) {
	h := servicetest.Start(t, threeUsers()...)
	paths := []string{
		"/manifest.webmanifest",
		"/sw.js",
		"/static/pwa.js",
		"/static/icons/icon-192.png",
		"/static/icons/icon-512.png",
		"/static/icons/icon-maskable-512.png",
		"/static/icons/apple-touch-icon.png",
	}
	for _, path := range paths {
		plain := h.Get(t, path)
		demo := h.GetWithHeaders(t, path, visitor())
		pinnedPage := h.GetWithHeaders(t, path, pinned("alex"))
		assert.Equal(t, http.StatusOK, plain.Status, path)
		assert.Equal(t, plain.Status, demo.Status, "demo: %s", path)
		assert.Equal(t, plain.Status, pinnedPage.Status, "pinned: %s", path)
	}
}

func TestTheServiceWorkerIsServedAtTheRootAsJavaScript(t *testing.T) {
	h := servicetest.Start(t, twoUsers()...)

	page := h.Get(t, "/sw.js")

	assert.Equal(t, http.StatusOK, page.Status)
	assert.Contains(t, page.Header.Get("Content-Type"), "javascript")
	assert.NotEmpty(t, page.Body)
}

func TestTheRegistrationScriptRegistersTheServiceWorkerAtTheRoot(t *testing.T) {
	h := servicetest.Start(t, twoUsers()...)

	page := h.Get(t, "/static/pwa.js")

	assert.Equal(t, http.StatusOK, page.Status)
	assert.Contains(t, page.Header.Get("Content-Type"), "javascript")
	assert.Regexp(t, regexp.MustCompile(`register\(\s*"/sw\.js"\s*,\s*\{\s*scope:\s*"/"\s*\}\)`), page.Body)
}
