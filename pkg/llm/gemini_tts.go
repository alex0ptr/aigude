package llm

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/alex0ptr/aigude/business"
	"google.golang.org/genai"
)

// DefaultGeminiTTSModel is the Gemini 3.8 Flash Lite text-to-speech model, the one that speaks unless a setting or a
// CastProfile names another.
const DefaultGeminiTTSModel = "gemini-3.8-flash-lite-tts"

// ServiceTierFlex and ServiceTierStandard are the values of the tts_service_tier setting.
const (
	ServiceTierFlex     = "flex"
	ServiceTierStandard = "standard"
)

// speechTimeout is how long one speech request may take.
const speechTimeout = 10 * time.Minute

// defaultPCMSampleRate is the rate assumed when Gemini's response carries none.
const defaultPCMSampleRate = 24000

// GeminiTTS implements business.TTS using Gemini's native audio output. Gemini's generateContent API answers an
// AUDIO response modality with 16-bit mono audio, 24kHz, wrapped in a WAV header. GeminiTTS hands out the bare PCM
// (the encoding to OGG lives in pkg/audio).
//
// Example usage:
//
//	tts, err := llm.NewGeminiTTS(apiKey, llm.ServiceTierFlex)
//	speech, err := tts.Synthesize("Hallo, willkommen zur Folge!",
//		business.Voice{Language: "de-DE", Name: "Achernar", Model: llm.DefaultGeminiTTSModel})
type GeminiTTS struct {
	client      *genai.Client
	ctx         context.Context
	serviceTier genai.ServiceTier
	timeout     time.Duration
}

var _ business.TTS = (*GeminiTTS)(nil)

// NewGeminiTTS creates a new Gemini TTS client.
// apiKey is the Google AI API key. The model that speaks comes with each call, in its Voice. serviceTier is the
// service tier every speech request is sent in: ServiceTierFlex or ServiceTierStandard.
func NewGeminiTTS(apiKey, serviceTier string) (*GeminiTTS, error) {
	slog.Debug("Creating Gemini TTS client", "serviceTier", serviceTier)
	tier, err := parseServiceTier(serviceTier)
	if err != nil {
		return nil, err
	}

	ctx := context.Background()
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  apiKey,
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		slog.Error("Failed to create Gemini TTS client", "error", err)
		return nil, fmt.Errorf("failed to create Gemini TTS client: %w", err)
	}

	return &GeminiTTS{client: client, ctx: ctx, serviceTier: tier, timeout: speechTimeout}, nil
}

// parseServiceTier maps the value of the tts_service_tier setting to the SDK's service tier.
func parseServiceTier(serviceTier string) (genai.ServiceTier, error) {
	switch serviceTier {
	case ServiceTierFlex:
		return genai.ServiceTierFlex, nil
	case ServiceTierStandard:
		return genai.ServiceTierStandard, nil
	default:
		return "", fmt.Errorf("tts_service_tier %q must be %q or %q", serviceTier, ServiceTierFlex, ServiceTierStandard)
	}
}

// Synthesize speaks the text in one Gemini call. The Voice names a BCP-47 language (e.g. "de-DE"), one of
// Gemini's prebuilt voices (e.g. "Achernar") and the model that speaks. The model takes the text as a verbatim
// transcript, so nothing but what is to be spoken goes into it.
func (g *GeminiTTS) Synthesize(text string, voice business.Voice) (business.Speech, business.Usage, error) {
	slog.Debug("Synthesizing speech", "textLength", len(text), "language", voice.Language, "voice", voice.Name,
		"model", voice.Model, "serviceTier", g.serviceTier)

	timeout := g.timeout
	if timeout <= 0 {
		timeout = speechTimeout
	}
	ctx, cancel := context.WithTimeout(g.ctx, timeout)
	defer cancel()
	resp, err := g.client.Models.GenerateContent(ctx, voice.Model, genai.Text(text), &genai.GenerateContentConfig{
		ResponseModalities: []string{"AUDIO"},
		ServiceTier:        g.serviceTier,
		SpeechConfig: &genai.SpeechConfig{
			LanguageCode: voice.Language,
			VoiceConfig: &genai.VoiceConfig{
				PrebuiltVoiceConfig: &genai.PrebuiltVoiceConfig{
					VoiceName: voice.Name,
				},
			},
		},
	})
	if err != nil {
		slog.Error("Failed to call Gemini TTS API", "error", err, "serviceTier", g.serviceTier)
		return business.Speech{}, nil, fmt.Errorf("failed to synthesize speech in service tier %s: %w", g.serviceTier, classify(err))
	}

	usage := speechUsage(resp)
	pcm, sampleRate, err := speechFromResponse(resp)
	if err != nil {
		return business.Speech{}, usage, fmt.Errorf("synthesize speech in service tier %s: %w", g.serviceTier, err)
	}
	slog.Debug("Received speech from Gemini", "bytes", len(pcm), "sampleRate", sampleRate)
	return business.Speech{PCM: pcm, SampleRate: sampleRate}, usage, nil
}

// speechFromResponse pulls the bare PCM and its sample rate out of the first inline audio of the response. Audio
// wrapped in a WAV header is unwrapped, raw PCM is taken as it is.
func speechFromResponse(resp *genai.GenerateContentResponse) ([]byte, int, error) {
	data, mimeType, err := extractAudio(resp)
	if err != nil {
		return nil, 0, err
	}
	if pcm, rate, ok := unwrapWAV(data); ok {
		slog.Debug("Unwrapped WAV audio", "mimeType", mimeType, "sampleRate", rate)
		return pcm, rate, nil
	}
	return data, parsePCMSampleRate(mimeType), nil
}

// unwrapWAV returns the samples and the sample rate of a WAV file; ok is false when data is not one.
func unwrapWAV(data []byte) (pcm []byte, sampleRate int, ok bool) {
	if len(data) < 12 || !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WAVE")) {
		return nil, 0, false
	}
	for pos := 12; pos+8 <= len(data); {
		id, size := string(data[pos:pos+4]), int(binary.LittleEndian.Uint32(data[pos+4:]))
		body := pos + 8
		slog.Debug("Reading WAV chunk", "chunk", id, "size", size)
		switch id {
		case "fmt ":
			if body+8 <= len(data) {
				sampleRate = int(binary.LittleEndian.Uint32(data[body+4:]))
			}
		case "data":
			end := min(body+size, len(data))
			return data[body:end], sampleRate, sampleRate > 0
		}
		pos = body + size + size%2
	}
	slog.Warn("WAV audio has no usable data chunk", "bytes", len(data))
	return nil, 0, false
}

// extractAudio pulls the raw audio bytes and MIME type out of the first
// candidate's first inline-data part.
func extractAudio(resp *genai.GenerateContentResponse) ([]byte, string, error) {
	if len(resp.Candidates) == 0 || resp.Candidates[0].Content == nil {
		return nil, "", fmt.Errorf("no candidates returned")
	}
	for _, part := range resp.Candidates[0].Content.Parts {
		if part.InlineData != nil && len(part.InlineData.Data) > 0 {
			return part.InlineData.Data, part.InlineData.MIMEType, nil
		}
	}
	return nil, "", fmt.Errorf("no audio data in response")
}

// parsePCMSampleRate extracts the sample rate from a MIME type like
// "audio/pcm;rate=24000", falling back to defaultPCMSampleRate.
func parsePCMSampleRate(mimeType string) int {
	for _, part := range strings.Split(mimeType, ";") {
		if rate, ok := strings.CutPrefix(strings.TrimSpace(part), "rate="); ok {
			if n, err := strconv.Atoi(rate); err == nil {
				return n
			}
		}
	}
	return defaultPCMSampleRate
}
