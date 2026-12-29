package llm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/alex0ptr/aigude/business"
	"github.com/alex0ptr/aigude/pkg/version"
)

// scriptRequestTimeout is how long one Script request may take.
const scriptRequestTimeout = 2 * time.Minute

// OpenAIOpts are the settings of an OpenAI-compatible Provider.
type OpenAIOpts struct {
	// ProviderID names the Provider in messages and logs.
	ProviderID string
	// APIKey is sent as bearer key.
	APIKey string
	// BaseURL is the address of the endpoint including its version path, e.g. https://opencode.ai/inference/go/v1.
	BaseURL string
	// Model is the model that writes Scripts from this Provider.
	Model string
	// Headers are sent verbatim with every request, after expanding {session} and {version}.
	Headers map[string]string
}

// OpenAI implements business.LLM against any endpoint that speaks OpenAI Chat Completions.
type OpenAI struct {
	opts    OpenAIOpts
	baseURL string
	http    *http.Client
	timeout time.Duration
}

var _ business.LLM = (*OpenAI)(nil)

// NewOpenAI creates a language model client for an OpenAI-compatible Provider.
func NewOpenAI(opts OpenAIOpts) *OpenAI {
	slog.Debug("Creating OpenAI-compatible client", "provider", opts.ProviderID, "baseURL", opts.BaseURL, "model", opts.Model)
	return &OpenAI{
		opts:    opts,
		baseURL: strings.TrimRight(opts.BaseURL, "/"),
		http:    &http.Client{},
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

// chatResponse is what the endpoint answers. Fields this service ignores, such as costs or a Provider's allowance,
// are not declared and are dropped when decoding.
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
	slog.Debug("Sending prompt to OpenAI-compatible Provider", "provider", o.opts.ProviderID, "model", o.opts.Model, "promptLength", len(prompt))
	body, err := json.Marshal(chatRequest{Model: o.opts.Model, Messages: []chatMessage{{Role: "user", Content: prompt}}})
	if err != nil {
		return "", nil, o.fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", nil, o.fail(err)
	}
	req.Header.Set("Authorization", "Bearer "+o.opts.APIKey)
	req.Header.Set("Content-Type", "application/json")
	session := newSessionID()
	for name, value := range o.opts.Headers {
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
	if resp.StatusCode != http.StatusOK {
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
	usage := chatUsage(decoded, o.opts.ProviderID)
	if len(decoded.Choices) == 0 || strings.TrimSpace(decoded.Choices[0].Message.Content) == "" {
		return "", usage, o.fail(errors.New("empty response content"))
	}
	content := decoded.Choices[0].Message.Content
	slog.Debug("Received response from OpenAI-compatible Provider", "provider", o.opts.ProviderID, "responseLength", len(content))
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

// newSessionID returns a fresh random UUID v4, the value {session} expands to in a configured header.
func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// fail wraps an error so that it names the Provider.
func (o *OpenAI) fail(err error) error {
	return fmt.Errorf("provider %q: %w", o.opts.ProviderID, err)
}

// excerpt is the start of what the endpoint sent, short enough for an error message.
func excerpt(answer []byte) string {
	const most = 200
	text := strings.TrimSpace(string(answer))
	if len(text) > most {
		text = text[:most]
	}
	return text
}
