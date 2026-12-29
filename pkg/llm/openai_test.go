package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/alex0ptr/aigude/business"
	"github.com/alex0ptr/aigude/pkg/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openAIAgainst serves the handler with an httptest server and builds an OpenAI-compatible Provider that talks to it.
func openAIAgainst(t *testing.T, headers map[string]string, handler http.HandlerFunc) *OpenAI {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewOpenAI("opencode", "secret-key", server.URL+"/v1", "glm-5.3", OpenAIOpts{Headers: headers})
}

func TestOpenAISendsOneChatCompletionAndReadsContentAndUsage(t *testing.T) {
	var method, path, authorization, contentType string
	var body struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	provider := openAIAgainst(t, nil, func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		authorization, contentType = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		_, _ = w.Write([]byte(`{
			"choices": [{"message": {"role": "assistant", "content": "Hallo"}}],
			"usage": {"prompt_tokens": 12, "completion_tokens": 7, "total_tokens": 19, "cost": 0.0012,
				"allowance": {"remaining": 5}},
			"cost": 0.0012
		}`))
	})

	content, usage, err := provider.SinglePrompt("Schreib den Script")

	require.NoError(t, err)
	assert.Equal(t, "Hallo", content)
	assert.Equal(t, business.Usage{
		{Kind: business.UsageScript, Unit: business.UnitInputTokens, Quantity: 12},
		{Kind: business.UsageScript, Unit: business.UnitOutputTokens, Quantity: 7},
	}, usage, "cost and allowance fields are ignored")
	assert.Equal(t, http.MethodPost, method)
	assert.Equal(t, "/v1/chat/completions", path)
	assert.Equal(t, "Bearer secret-key", authorization)
	assert.Equal(t, "application/json", contentType)
	assert.Equal(t, "glm-5.3", body.Model)
	require.Len(t, body.Messages, 1)
	assert.Equal(t, "user", body.Messages[0].Role)
	assert.Equal(t, "Schreib den Script", body.Messages[0].Content)
}

func TestOpenAIAppendsTheCompletionsPathToABaseURLWithSlash(t *testing.T) {
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	t.Cleanup(server.Close)
	provider := NewOpenAI("opencode", "secret-key", server.URL+"/v1/", "m", OpenAIOpts{})

	_, _, err := provider.SinglePrompt("hi")

	require.NoError(t, err)
	assert.Equal(t, "/v1/chat/completions", path)
}

func TestOpenAIExpandsTheConfiguredHeadersOnEveryRequest(t *testing.T) {
	var sessions, userAgents, customs []string
	provider := openAIAgainst(t, map[string]string{
		"x-opencode-session": "{session}",
		"X-Agent":            "aigude/{version}",
		"X-Custom":           "fixed",
	}, func(w http.ResponseWriter, r *http.Request) {
		sessions = append(sessions, r.Header.Get("x-opencode-session"))
		userAgents = append(userAgents, r.Header.Get("X-Agent"))
		customs = append(customs, r.Header.Get("X-Custom"))
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	})

	for range 2 {
		_, _, err := provider.SinglePrompt("hi")
		require.NoError(t, err)
	}

	require.Len(t, sessions, 2)
	assert.NotEqual(t, sessions[0], sessions[1], "every Script request is a new conversation")
	for _, session := range sessions {
		assert.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`, session)
	}
	assert.Equal(t, []string{"aigude/" + version.String(), "aigude/" + version.String()}, userAgents)
	assert.Equal(t, []string{"fixed", "fixed"}, customs)
}

func TestOpenAIClassifiesFailuresAndNamesTheProvider(t *testing.T) {
	for _, tc := range []struct {
		status    int
		transient bool
	}{
		{http.StatusBadRequest, false},
		{http.StatusUnauthorized, false},
		{http.StatusForbidden, false},
		{http.StatusTooManyRequests, true},
		{http.StatusInternalServerError, true},
		{http.StatusServiceUnavailable, true},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			provider := openAIAgainst(t, nil, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, `{"error":"nope"}`)
			})

			_, _, err := provider.SinglePrompt("hi")

			require.Error(t, err)
			assert.Equal(t, tc.transient, errors.Is(err, business.ErrTransient))
			assert.Contains(t, err.Error(), "opencode")
			assert.Contains(t, err.Error(), strconv.Itoa(tc.status))
			assert.Contains(t, err.Error(), "nope")
			assert.NotContains(t, err.Error(), "secret-key")
		})
	}
}

func TestOpenAIEmptyContentIsNotTransient(t *testing.T) {
	for name, body := range map[string]string{
		"blank content": `{"choices":[{"message":{"content":"  "}}]}`,
		"no choices":    `{"choices":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			provider := openAIAgainst(t, nil, func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, body)
			})

			_, _, err := provider.SinglePrompt("hi")

			require.Error(t, err)
			assert.False(t, errors.Is(err, business.ErrTransient))
			assert.Contains(t, err.Error(), "opencode")
		})
	}
}

func TestOpenAIASlowRequestTimesOutAsATransientError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	t.Cleanup(server.Close)
	provider := NewOpenAI("opencode", "secret-key", server.URL, "m", OpenAIOpts{})
	provider.timeout = 50 * time.Millisecond

	_, _, err := provider.SinglePrompt("hi")

	require.Error(t, err)
	assert.ErrorIs(t, err, business.ErrTransient)
	assert.Contains(t, err.Error(), "opencode")
	assert.NotContains(t, err.Error(), "secret-key")
}

func TestOpenAINetworkErrorIsTransient(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()
	provider := NewOpenAI("opencode", "secret-key", url, "m", OpenAIOpts{})

	_, _, err := provider.SinglePrompt("hi")

	require.Error(t, err)
	assert.ErrorIs(t, err, business.ErrTransient)
	assert.Contains(t, err.Error(), "opencode")
	assert.NotContains(t, err.Error(), "secret-key")
}

func TestNewOpenAIUsesTheTwoMinuteTimeout(t *testing.T) {
	provider := NewOpenAI("opencode", "secret-key", "https://example.org/v1", "m", OpenAIOpts{})

	assert.Equal(t, 2*time.Minute, provider.timeout)
}

func TestOpenAIAcceptsAnySuccessStatus(t *testing.T) {
	provider := openAIAgainst(t, nil, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"Hallo"}}]}`)
	})

	content, _, err := provider.SinglePrompt("hi")

	require.NoError(t, err)
	assert.Equal(t, "Hallo", content)
}

func TestOpenAIErrorExcerptStaysValidUTF8(t *testing.T) {
	provider := openAIAgainst(t, nil, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, strings.Repeat("a", 199)+"ü"+strings.Repeat("b", 50))
	})

	_, _, err := provider.SinglePrompt("hi")

	require.Error(t, err)
	assert.True(t, utf8.ValidString(err.Error()), err.Error())
}
