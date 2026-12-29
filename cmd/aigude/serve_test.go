package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/alex0ptr/aigude/business"
	"github.com/alex0ptr/aigude/pkg/audio"
	"github.com/alex0ptr/aigude/pkg/settings"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeRefusesToStartWithoutFfmpeg(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	cmd := newRootCommand()
	cmd.SetArgs([]string{"serve"})

	err := cmd.Execute()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ffmpeg")
	assert.Contains(t, err.Error(), "PATH")
}

func TestServeNeedsTheFirecrawlKeyForTheHostedAddress(t *testing.T) {
	tests := map[string][]string{
		"by default":                   {"serve"},
		"however the address is spelt": {"serve", "--firecrawl-url", "https://API.firecrawl.dev/"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			if !audio.Available() {
				t.Skip("ffmpeg not found on PATH")
			}
			t.Chdir(t.TempDir())
			t.Setenv("GEMINI_API_KEY", "a-gemini-key")
			t.Setenv("FIRECRAWL_API_KEY", "")
			cmd := newRootCommand()
			cmd.SetArgs(args)

			err := cmd.Execute()

			require.Error(t, err)
			assert.Contains(t, err.Error(), "FIRECRAWL_API_KEY")
		})
	}
}

func TestServeRefusesToStartWhenAProviderKeyIsMissing(t *testing.T) {
	if !audio.Available() {
		t.Skip("ffmpeg not found on PATH")
	}
	tests := map[string]struct {
		config       string
		geminiKey    string
		opencodeKey  string
		wantProvider string
		wantVariable string
	}{
		"the default Provider": {
			geminiKey: "", wantProvider: "gemini", wantVariable: "GEMINI_API_KEY",
		},
		"another Provider": {
			config: `
default_provider = "gemini"

[[providers]]
id = "gemini"
kind = "gemini"
api_key_env = "GEMINI_API_KEY"
model = "gemini-flash-latest"

[[providers]]
id = "opencode"
kind = "gemini"
api_key_env = "OPENCODE_API_KEY"
model = "glm-5.3"
`,
			geminiKey: "a-gemini-key", opencodeKey: "", wantProvider: "opencode", wantVariable: "OPENCODE_API_KEY",
		},
		"an openai Provider": {
			config: `
default_provider = "gemini"

[[providers]]
id = "gemini"
kind = "gemini"
api_key_env = "GEMINI_API_KEY"
model = "gemini-flash-latest"

[[providers]]
id = "opencode"
kind = "openai"
base_url = "https://opencode.ai/inference/go/v1"
api_key_env = "OPENCODE_API_KEY"
model = "glm-5.3"
headers = { x-opencode-session = "{session}" }
`,
			geminiKey: "a-gemini-key", opencodeKey: "", wantProvider: "opencode", wantVariable: "OPENCODE_API_KEY",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if tt.config != "" {
				require.NoError(t, os.WriteFile("aigude.toml", []byte(tt.config), 0o600))
			}
			t.Setenv("GEMINI_API_KEY", tt.geminiKey)
			t.Setenv("OPENCODE_API_KEY", tt.opencodeKey)
			cmd := newRootCommand()
			cmd.SetArgs([]string{"serve"})

			err := cmd.Execute()

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantProvider)
			assert.Contains(t, err.Error(), tt.wantVariable)
		})
	}
}

func TestScriptWritersBuildAnOpenAICompatibleProvider(t *testing.T) {
	t.Setenv("OPENCODE_API_KEY", "an-opencode-key")
	t.Setenv("GEMINI_API_KEY", "a-gemini-key")
	var path, authorization, session, userAgent string
	var body struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, authorization = r.URL.Path, r.Header.Get("Authorization")
		session, userAgent = r.Header.Get("x-opencode-session"), r.Header.Get("User-Agent")
		_ = json.NewDecoder(r.Body).Decode(&body)
		answer := "title = '''Morgen'''\n\n[[section]]\nheading = '''Intro'''\nsources = []\ntext = '''\nGuten Morgen.\n'''\n"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": answer}}},
			"usage":   map[string]int{"prompt_tokens": 100, "completion_tokens": 50},
		})
	}))
	t.Cleanup(server.Close)
	cfg := settings.Defaults()
	cfg.Providers = append(cfg.Providers, settings.Provider{
		ID: "opencode", Kind: settings.ProviderKindOpenAI, APIKeyEnv: "OPENCODE_API_KEY", Model: "glm-5.3",
		BaseURL: server.URL + "/v1",
		Headers: map[string]string{"x-opencode-session": "{session}", "User-Agent": "aigude/{version}"},
	})
	cfg.DefaultProvider = "opencode"

	writers, err := scriptWriters(cfg)
	require.NoError(t, err)
	script, usage, err := writers[cfg.DefaultProvider].WriteScript("Regeln", "Stil", []business.Content{{Title: "Artikel", Body: "Text"}})

	require.NoError(t, err)
	assert.Equal(t, "Morgen", script.Title)
	require.Len(t, script.Sections, 1)
	assert.Equal(t, "Guten Morgen.", script.Sections[0].Body)
	assert.Equal(t, business.Usage{
		{Kind: business.UsageScript, Unit: business.UnitInputTokens, Quantity: 100},
		{Kind: business.UsageScript, Unit: business.UnitOutputTokens, Quantity: 50},
	}, usage)
	assert.Equal(t, "/v1/chat/completions", path)
	assert.Equal(t, "Bearer an-opencode-key", authorization)
	assert.Equal(t, "glm-5.3", body.Model)
	assert.NotEmpty(t, session)
	assert.Contains(t, userAgent, "aigude/")
	require.Len(t, body.Messages, 1)
	assert.Contains(t, body.Messages[0].Content, "Regeln")
}

func TestServeNeedsNoFirecrawlKeyForAnotherAddress(t *testing.T) {
	if !audio.Available() {
		t.Skip("ffmpeg not found on PATH")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GEMINI_API_KEY", "a-gemini-key")
	t.Setenv("FIRECRAWL_API_KEY", "")
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	cmd := newRootCommand()
	cmd.SetArgs([]string{"serve", "--firecrawl-url", "http://localhost:3002", "--data-dir", filepath.Join(blocker, "data")})

	err := cmd.Execute()

	require.Error(t, err, "the data folder cannot be made, which ends the start after the keys were checked")
	assert.Contains(t, err.Error(), "data folder")
	assert.NotContains(t, err.Error(), "FIRECRAWL_API_KEY")
}
