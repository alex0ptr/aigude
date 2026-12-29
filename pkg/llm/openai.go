package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alex0ptr/aigude/business"
	"github.com/alex0ptr/aigude/pkg"
	"github.com/alex0ptr/aigude/pkg/version"
	"github.com/google/uuid"
)

// scriptRequestTimeout is how long one Script request may take.
const scriptRequestTimeout = 2 * time.Minute

// OpenAIOpts are the optional settings of an OpenAI-compatible Provider.
type OpenAIOpts struct {
	// Headers are sent verbatim with every request, after expanding {session} to a fresh UUID v4 and {version} to
	// the service version.
	Headers map[string]string
}

// OpenAI implements business.LLM against any endpoint that speaks OpenAI Chat Completions.
type OpenAI struct {
	providerID string
	apiKey     string
	baseURL    string
	model      string
	headers    map[string]string
	http       *http.Client
	timeout    time.Duration
}

var _ business.LLM = (*OpenAI)(nil)

// NewOpenAI creates a language model client for an OpenAI-compatible Provider. providerID names the Provider in
// messages and logs; baseURL is the address of the endpoint including its version path, for example
// https://opencode.ai/inference/go/v1.
func NewOpenAI(providerID, apiKey, baseURL, model string, opts OpenAIOpts) *OpenAI {
	slog.Debug("Creating OpenAI-compatible client", "provider", providerID, "baseURL", baseURL, "model", model)
	return &OpenAI{
		providerID: providerID,
		apiKey:     apiKey,
		baseURL:    strings.TrimRight(baseURL, "/"),
		model:      model,
		headers:    opts.Headers,
		// The request context bounds each call, so the client has no timeout of its own.
		http:    pkg.NewHTTPClient(0),
		timeout: scriptRequestTimeout,
	}
}

// chatRequest is the body of POST {base_url}/chat/completions.
type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
}

// chatMessage is one message of the conversation.
type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// chatResponse is the answer of the endpoint: choices with their messages and the token counts. Fields this service
// has no use for are dropped when decoding.
type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

// SinglePrompt sends the prompt as a single user message and returns the content of the first choice together with
// what the answer consumed (UsageScript). 429, 5xx, network errors and a request timeout are transient; any other
// non-2xx response, an answer that cannot be read and empty content fail at once.
func (o *OpenAI) SinglePrompt(prompt string) (string, business.Usage, error) {
	slog.Debug("Sending prompt to OpenAI-compatible Provider", "provider", o.providerID, "model", o.model, "promptLength", len(prompt))
	body, err := json.Marshal(chatRequest{Model: o.model, Messages: []chatMessage{{Role: "user", Content: prompt}}})
	if err != nil {
		return "", nil, o.fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", nil, o.fail(err)
	}
	req.Header.Set("Authorization", "Bearer "+o.apiKey)
	req.Header.Set("Content-Type", "application/json")
	session := uuid.NewString()
	for name, value := range o.headers {
		expanded := strings.NewReplacer("{session}", session, "{version}", version.String()).Replace(value)
		req.Header.Set(name, expanded)
	}

	resp, err := o.http.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", nil, o.fail(fmt.Errorf("%w: request timed out after %s", business.ErrTransient, o.timeout))
		}
		return "", nil, o.fail(fmt.Errorf("%w: %w", business.ErrTransient, err))
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, o.fail(fmt.Errorf("%w: read answer: %w", business.ErrTransient, err))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("chat completions answered %s: %s", resp.Status, excerpt(answer))
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
			err = fmt.Errorf("%w: %w", business.ErrTransient, err)
		}
		return "", nil, o.fail(err)
	}

	var decoded chatResponse
	if err := json.Unmarshal(answer, &decoded); err != nil {
		return "", nil, o.fail(fmt.Errorf("decode answer: %w", err))
	}
	usage := chatUsage(decoded, o.providerID)
	if len(decoded.Choices) == 0 || strings.TrimSpace(decoded.Choices[0].Message.Content) == "" {
		return "", usage, o.fail(errors.New("empty response content"))
	}
	content := decoded.Choices[0].Message.Content
	slog.Debug("Received response from OpenAI-compatible Provider", "provider", o.providerID, "responseLength", len(content))
	return content, usage, nil
}

// chatUsage is what the answer reports: the prompt tokens as input and the completion tokens (reasoning included) as
// output. An answer without usage reports nothing.
func chatUsage(decoded chatResponse, providerID string) business.Usage {
	if decoded.Usage == nil {
		slog.Warn("Provider answered without usage, the Script reports no Usage", "provider", providerID)
		return nil
	}
	return nonZero(
		business.UsageItem{Kind: business.UsageScript, Unit: business.UnitInputTokens, Quantity: decoded.Usage.PromptTokens},
		business.UsageItem{Kind: business.UsageScript, Unit: business.UnitOutputTokens, Quantity: decoded.Usage.CompletionTokens},
	)
}

// fail wraps an error so that it names the Provider.
func (o *OpenAI) fail(err error) error {
	return fmt.Errorf("provider %q: %w", o.providerID, err)
}

// excerpt is the start of what the endpoint sent, short enough for an error message.
func excerpt(answer []byte) string {
	const most = 200
	text := strings.TrimSpace(string(answer))
	if len(text) > most {
		cut := most
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut]
	}
	return text
}
