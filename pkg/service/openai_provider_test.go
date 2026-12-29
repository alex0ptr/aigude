package service_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alex0ptr/aigude/business"
	"github.com/alex0ptr/aigude/pkg/llm"
	"github.com/alex0ptr/aigude/pkg/scripttoml"
	"github.com/alex0ptr/aigude/pkg/service/servicetest"
	"github.com/alex0ptr/aigude/pkg/settings"
	"github.com/alex0ptr/aigude/pkg/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openAIScript is the answer an OpenAI-compatible endpoint gives as the Script of an Episode.
const openAIScript = `title = '''Aus dem Abo'''

[[section]]
heading = '''Intro'''
sources = []
text = '''
Guten Morgen.
'''

[[section]]
heading = '''Thema'''
sources = [1]
text = '''
Das ist die Nachricht.
'''
`

func TestAnOpenAICompatibleDefaultProviderWritesAReadyEpisode(t *testing.T) {
	var calls int
	var authorization, session, userAgent, model string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		authorization, session, userAgent = r.Header.Get("Authorization"), r.Header.Get("x-opencode-session"), r.Header.Get("User-Agent")
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": openAIScript}}},
			"usage":   map[string]int{"prompt_tokens": 1200, "completion_tokens": 400},
		})
	}))
	t.Cleanup(server.Close)

	feed := servicetest.ServeFeed(t, feedWith("Neue Nachricht", "https://example.org/a", "Kurztext"))
	provider := settings.Provider{
		ID: "opencode", Kind: settings.ProviderKindOpenAI, APIKeyEnv: "OPENCODE_API_KEY", Model: "glm-5.3",
		BaseURL: server.URL + "/v1",
		Headers: map[string]string{"x-opencode-session": "{session}", "User-Agent": "aigude/{version}"},
	}
	writer := scripttoml.New(llm.NewOpenAI(llm.OpenAIOpts{
		ProviderID: provider.ID, APIKey: "an-opencode-key", BaseURL: provider.BaseURL, Model: provider.Model,
		Headers: provider.Headers,
	}))
	h := servicetest.Start(t,
		servicetest.WithSettings(func(s *settings.Settings) {
			s.Providers = append(s.Providers, provider)
			s.DefaultProvider = provider.ID
		}),
		servicetest.WithWriters(map[string]business.ScriptWriter{provider.ID: writer}),
		servicetest.WithUserConfigFile("alex.toml", generatingFile(feed, "")),
	)
	h.TTS.Length = time.Second

	posted := h.Post(t, "/cast-profiles/morning/generate")
	require.Equal(t, http.StatusOK, posted.Status)
	overview := h.WaitFor(t, "/", "the Episode written through the Provider", func(p servicetest.Page) bool {
		return strings.Contains(p.Body, "Aus dem Abo")
	})

	id := episodeLink.FindStringSubmatch(overview.Body)
	require.NotNil(t, id, "the Episode links to its page")
	page := h.Get(t, "/episodes/"+id[1])
	assert.Contains(t, page.Body, "Das ist die Nachricht.")
	assert.Contains(t, page.Body, "Script input tokens: 1,200", "the Script Usage of the Provider is shown")
	assert.Contains(t, page.Body, "Script output tokens: 400")
	assert.Equal(t, "Bearer an-opencode-key", authorization)
	assert.Equal(t, "glm-5.3", model)
	assert.NotEmpty(t, session)
	assert.Regexp(t, regexp.MustCompile(`^aigude/`+regexp.QuoteMeta(version.String())+`$`), userAgent)
	assert.GreaterOrEqual(t, calls, 1)
}
