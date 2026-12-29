package service_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/alex0ptr/aigude/business"
	"github.com/alex0ptr/aigude/pkg/service/servicetest"
	"github.com/alex0ptr/aigude/pkg/settings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scriptTitled is threeSections with the given title, to tell which Provider wrote the Script.
func scriptTitled(title string) business.Script {
	script := threeSections()
	script.Title = title
	return script
}

// providerFile is a User Config file with one CastProfile that reads the given feed and carries the extra keys.
func providerFile(extraKeys, displayName, feedURL string) string {
	return fmt.Sprintf(`
[user]
id = "alex"
display_name = "Alex"

[cast_profiles.morning]
display_name = %q
max_lookback = "24h"
%s

[cast_profiles.morning.subscriptions.news]
display_name = "News"
kind = "rss"
url = %q
`, displayName, extraKeys, feedURL)
}

func TestACastProfileProviderComesFromTheUserConfigAndAReloadSwitchesIt(t *testing.T) {
	pinnedFeed := servicetest.ServeFeed(t, feedWith("Neue Nachricht", "https://example.org/a", "Kurztext"))
	defaultFeed := servicetest.ServeFeed(t, feedWith("Andere Nachricht", "https://example.org/b", "Kurztext"))
	geminiWriter := &servicetest.FakeScriptWriter{Script: scriptTitled("Vom Gemini")}
	openCodeWriter := &servicetest.FakeScriptWriter{Script: scriptTitled("Vom OpenCode")}
	openCode := settings.Provider{
		ID: "opencode", Kind: settings.ProviderKindOpenAI, APIKeyEnv: "OPENCODE_API_KEY", Model: "glm-5.3",
		BaseURL: "https://opencode.example/v1",
	}
	h := servicetest.Start(t,
		servicetest.WithSettings(func(s *settings.Settings) { s.Providers = append(s.Providers, openCode) }),
		servicetest.WithWriters(map[string]business.ScriptWriter{"gemini": geminiWriter, "opencode": openCodeWriter}),
		servicetest.WithUserConfigFile("alex.toml", providerFile(`provider = "opencode"`, "Morning briefing", pinnedFeed)),
	)
	h.TTS.Length = 100 * time.Millisecond

	require.Equal(t, 200, h.Post(t, "/cast-profiles/morning/generate").Status)
	h.WaitFor(t, "/", "the Episode written through the pinned Provider", pageContains("Vom OpenCode"))
	assert.Len(t, openCodeWriter.Requests(), 1)
	assert.Empty(t, geminiWriter.Requests(), "the default Provider is not asked")

	servicetest.WriteUserConfig(t, h.Settings, "alex.toml", providerFile("", "Morning briefing reloaded", defaultFeed))
	h.WaitFor(t, "/", "the edited User Config", pageContains("Morning briefing reloaded"))

	require.Equal(t, 200, h.Post(t, "/cast-profiles/morning/generate").Status)
	h.WaitFor(t, "/", "the Episode written through the default Provider", pageContains("Vom Gemini"))
	assert.Len(t, geminiWriter.Requests(), 1)
	assert.Len(t, openCodeWriter.Requests(), 1, "the pinned Provider is not asked again")
}
