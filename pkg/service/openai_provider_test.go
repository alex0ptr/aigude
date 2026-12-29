package service_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alex0ptr/aigude/business"
	"github.com/alex0ptr/aigude/pkg/llm"
	"github.com/alex0ptr/aigude/pkg/scripttoml"
	"github.com/alex0ptr/aigude/pkg/service/servicetest"
	"github.com/alex0ptr/aigude/pkg/settings"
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
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		Headers: map[string]string{"x-opencode-session": "{session}"},
	}
	writer := scripttoml.New(llm.NewOpenAI(provider.ID, "an-opencode-key", provider.BaseURL, provider.Model,
		llm.OpenAIOpts{Headers: provider.Headers}))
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
}
