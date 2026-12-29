package llm

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alex0ptr/aigude/business"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
)

// wavOf wraps 16-bit mono PCM in a WAV file with the canonical 44 byte header.
func wavOf(pcm []byte, sampleRate int) []byte {
	header := make([]byte, 44)
	copy(header[0:], "RIFF")
	binary.LittleEndian.PutUint32(header[4:], uint32(36+len(pcm)))
	copy(header[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:], 16)
	binary.LittleEndian.PutUint16(header[20:], 1) // PCM
	binary.LittleEndian.PutUint16(header[22:], 1) // mono
	binary.LittleEndian.PutUint32(header[24:], uint32(sampleRate))
	binary.LittleEndian.PutUint32(header[28:], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(header[32:], 2)
	binary.LittleEndian.PutUint16(header[34:], 16)
	copy(header[36:], "data")
	binary.LittleEndian.PutUint32(header[40:], uint32(len(pcm)))
	return append(header, pcm...)
}

func responseWith(mimeType string, data []byte) *genai.GenerateContentResponse {
	return &genai.GenerateContentResponse{Candidates: []*genai.Candidate{{
		Content: &genai.Content{Parts: []*genai.Part{{InlineData: &genai.Blob{MIMEType: mimeType, Data: data}}}},
	}}}
}

func TestSpeechFromResponseDropsTheWavHeader(t *testing.T) {
	samples := []byte{1, 0, 2, 0, 3, 0, 4, 0}

	pcm, rate, err := speechFromResponse(responseWith("audio/wav", wavOf(samples, 24000)))

	require.NoError(t, err)
	assert.Equal(t, samples, pcm, "the header is not audio")
	assert.Equal(t, 24000, rate)
}

func TestSpeechFromResponseTakesTheRateFromTheWavHeader(t *testing.T) {
	_, rate, err := speechFromResponse(responseWith("audio/wav", wavOf([]byte{1, 0}, 16000)))

	require.NoError(t, err)
	assert.Equal(t, 16000, rate)
}

func TestSpeechFromResponseKeepsRawPCM(t *testing.T) {
	samples := []byte{1, 0, 2, 0}

	pcm, rate, err := speechFromResponse(responseWith("audio/L16;codec=pcm;rate=22050", samples))

	require.NoError(t, err)
	assert.Equal(t, samples, pcm)
	assert.Equal(t, 22050, rate)
}

func TestSpeechFromResponseFailsWithoutAudio(t *testing.T) {
	_, _, err := speechFromResponse(&genai.GenerateContentResponse{})

	require.Error(t, err)
}

func TestSynthesizeAsksTheModelOfTheVoice(t *testing.T) {
	var path string
	tts := ttsAgainst(t, genai.ServiceTierFlex, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewEncoder(w).Encode(responseWith("audio/wav", wavOf([]byte{1, 0}, 24000)))
	})

	_, _, err := tts.Synthesize("Hallo", business.Voice{Language: "de-DE", Name: "Achernar", Model: "gemini-3.8-flash-lite-tts"})

	require.NoError(t, err)
	assert.Contains(t, path, "/models/gemini-3.8-flash-lite-tts:generateContent")
}

func TestNewGeminiTTSAppliesTheServiceTierAndTheTenMinuteTimeout(t *testing.T) {
	for _, tc := range []struct {
		setting ServiceTier
		want    genai.ServiceTier
	}{
		{ServiceTierFlex, genai.ServiceTierFlex},
		{ServiceTierStandard, genai.ServiceTierStandard},
	} {
		t.Run(string(tc.setting), func(t *testing.T) {
			tts, err := NewGeminiTTS("key", tc.setting)

			require.NoError(t, err)
			assert.Equal(t, tc.want, tts.serviceTier)
			assert.Equal(t, 10*time.Minute, tts.timeout)
		})
	}
}

// ttsAgainst serves the given handler with an httptest server and builds a GeminiTTS that talks to it.
func ttsAgainst(t *testing.T, serviceTier genai.ServiceTier, timeout time.Duration, handler http.HandlerFunc) *GeminiTTS {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := genai.NewClient(context.Background(), &genai.ClientConfig{
		APIKey: "secret-key", Backend: genai.BackendGeminiAPI, HTTPOptions: genai.HTTPOptions{BaseURL: server.URL},
	})
	require.NoError(t, err)
	return &GeminiTTS{client: client, ctx: context.Background(), serviceTier: serviceTier, timeout: timeout}
}

func TestSynthesizeSendsTheServiceTier(t *testing.T) {
	for _, tc := range []struct {
		tier genai.ServiceTier
		want string
	}{
		{genai.ServiceTierFlex, "flex"},
		{genai.ServiceTierStandard, "standard"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			var body map[string]any
			tts := ttsAgainst(t, tc.tier, time.Minute, func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(responseWith("audio/wav", wavOf([]byte{1, 0}, 24000)))
			})

			_, _, err := tts.Synthesize("Hallo", business.Voice{Language: "de-DE", Name: "Achernar", Model: "gemini-3.8-flash-lite-tts"})

			require.NoError(t, err)
			assert.Equal(t, tc.want, body["serviceTier"])
		})
	}
}

func TestASlowSpeechRequestTimesOutAsATransientErrorNamingTheTier(t *testing.T) {
	tts := ttsAgainst(t, genai.ServiceTierFlex, 50*time.Millisecond, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	})

	_, _, err := tts.Synthesize("Hallo", business.Voice{Language: "de-DE", Name: "Achernar", Model: "gemini-3.8-flash-lite-tts"})

	require.Error(t, err)
	assert.ErrorIs(t, err, business.ErrTransient)
	assert.Contains(t, err.Error(), "flex")
	assert.NotContains(t, err.Error(), "secret-key")
}

func TestSynthesizeClassifiesFailuresAndNamesTheTier(t *testing.T) {
	for _, tc := range []struct {
		status    int
		transient bool
	}{
		{http.StatusTooManyRequests, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusBadRequest, false},
		{http.StatusUnauthorized, false},
		{http.StatusForbidden, false},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			tts := ttsAgainst(t, genai.ServiceTierStandard, time.Minute, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"error":{"code":%d,"message":"nope"}}`, tc.status)
			})

			_, _, err := tts.Synthesize("Hallo", business.Voice{Language: "de-DE", Name: "Achernar", Model: "gemini-3.8-flash-lite-tts"})

			require.Error(t, err)
			assert.Equal(t, tc.transient, errors.Is(err, business.ErrTransient))
			assert.Contains(t, err.Error(), "standard")
			assert.Contains(t, err.Error(), "nope")
			assert.NotContains(t, err.Error(), "secret-key")
		})
	}
}
