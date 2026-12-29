package business

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeWriter is a ScriptWriter that returns a fixed Script and remembers what it was asked.
type fakeWriter struct {
	script   Script
	err      error
	usage    Usage
	system   string
	style    string
	contents []Content
	calls    int
}

func (f *fakeWriter) WriteScript(system, style string, contents []Content) (Script, Usage, error) {
	f.calls++
	f.system, f.style, f.contents = system, style, contents
	return f.script, f.usage, f.err
}

// flakyWriter fails the first calls with the given errors and writes its Script afterwards. Every call consumes one
// input token, also when it fails.
type flakyWriter struct {
	script Script
	errs   []error
	calls  int
}

func (f *flakyWriter) WriteScript(string, string, []Content) (Script, Usage, error) {
	usage := Usage{{UsageScript, UnitInputTokens, 1}}
	f.calls++
	if f.calls <= len(f.errs) {
		return Script{}, usage, f.errs[f.calls-1]
	}
	return f.script, usage, nil
}

// testEpisodes are Episodes that only write Scripts, on 29 October 2026 in Berlin, in German with a budget of 4000 words.
func testEpisodes(writer ScriptWriter) *Episodes {
	return testEpisodesWith(writer, nil, nil, nil, 0)
}

// testEpisodesWith are testEpisodes that also speak, encode and keep Episodes, with the pause between Sections.
func testEpisodesWith(writer ScriptWriter, tts TTS, encoder AudioEncoder, repository EpisodeRepository, pause time.Duration) *Episodes {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	clock := fixedClock{time.Date(2026, time.October, 29, 7, 0, 0, 0, time.UTC)}
	return NewEpisodes(map[string]ScriptWriter{"default": writer}, "default", tts, encoder, repository, clock, berlin,
		Voice{Language: "de-DE", Name: "Achernar", Model: "default-model"}, 4000, 12000, pause)
}

// fixedClock is a Clock that stands still.
type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

func (c fixedClock) Sleep(time.Duration) {}

func twoItems() []Content { return []Content{{Title: "one"}, {Title: "two"}} }

func TestGenerateScriptHandsTheWriterRulesStyleAndContents(t *testing.T) {
	writer := &fakeWriter{script: Script{Title: "T"}}
	episodes := testEpisodes(writer)

	_, _, err := episodes.GenerateScript(CastProfile{Name: "Test", UserPrompt: "Be brief."}, twoItems())

	require.NoError(t, err)
	assert.Equal(t, "Be brief.", writer.style)
	assert.Equal(t, twoItems(), writer.contents)
	assert.Contains(t, writer.system, "German", "the rules are rendered for the language")
	assert.NotContains(t, writer.system, "{", "no placeholder is left in the rules")
}

func TestGenerateScriptUsesTheDefaultStyleWhenTheProfileHasNone(t *testing.T) {
	writer := &fakeWriter{script: Script{Title: "T"}}
	episodes := testEpisodes(writer)

	_, _, err := episodes.GenerateScript(CastProfile{Name: "Test"}, twoItems())

	require.NoError(t, err)
	assert.NotEmpty(t, writer.style)
	assert.Equal(t, defaultUserPrompt, writer.style)
}

// scriptEpisodes are Episodes whose Script writers are the given ones per Provider id, with the clock that remembers
// the waits and one Subscription with an item.
func scriptEpisodes(writers map[string]ScriptWriter, defaultProvider string, slept *[]time.Duration) (*Episodes, *recordingRepository, CastProfile) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	clock := sleepingClock{fixedClock: fixedClock{time.Date(2026, time.October, 29, 7, 0, 0, 0, time.UTC)}, slept: slept}
	repository := &recordingRepository{}
	episodes := NewEpisodes(writers, defaultProvider, lengthTTS{}, &recordingEncoder{}, repository, clock, berlin,
		Voice{Language: "de-DE", Name: "Achernar", Model: "default-model"}, 4000, 12000, 0)
	profile := CastProfile{ID: "p", Name: "P", Subscriptions: []Subscription{{Repository: oneItem{}}}}
	return episodes, repository, profile
}

func TestTheDefaultProviderWritesTheScript(t *testing.T) {
	defaultWriter := &fakeWriter{script: Script{Title: "Vom Default"}}
	otherWriter := &fakeWriter{script: Script{Title: "Vom Anderen"}}
	var slept []time.Duration
	episodes, _, profile := scriptEpisodes(map[string]ScriptWriter{"opencode": defaultWriter, "gemini": otherWriter}, "opencode", &slept)

	script, _, err := episodes.GenerateScript(profile, twoItems())

	require.NoError(t, err)
	assert.Equal(t, "Vom Default", script.Title)
	assert.Equal(t, 1, defaultWriter.calls)
	assert.Zero(t, otherWriter.calls, "no other Provider is asked")
}

func TestACastProfileProviderWritesItsScript(t *testing.T) {
	defaultWriter := &fakeWriter{script: Script{Title: "Vom Default"}}
	ownWriter := &fakeWriter{script: Script{Title: "Vom Eigenen"}}
	var slept []time.Duration
	episodes, _, profile := scriptEpisodes(map[string]ScriptWriter{"opencode": defaultWriter, "gemini": ownWriter}, "opencode", &slept)
	profile.Provider = "gemini"

	script, _, err := episodes.GenerateScript(profile, twoItems())

	require.NoError(t, err)
	assert.Equal(t, "Vom Eigenen", script.Title)
	assert.Equal(t, 1, ownWriter.calls)
	assert.Zero(t, defaultWriter.calls, "the default Provider is not asked")
}

func TestScriptErrorsAreRetriedWithTheShortWaitsOrFailNamingTheProvider(t *testing.T) {
	tests := []struct {
		name      string
		errs      []error
		wantCalls int
		wantSlept []time.Duration
		wantErr   string
	}{
		{"transient failures are retried then succeed", []error{transient, transient}, retryAttempts,
			[]time.Duration{initialWait, 2 * initialWait}, ""},
		{"three transient failures fail the Episode", []error{transient, transient, transient}, retryAttempts,
			[]time.Duration{initialWait, 2 * initialWait}, "rate limited"},
		{"a permanent error fails at once", []error{errors.New("model does not exist")}, 1, nil, "model does not exist"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writer := &flakyWriter{script: Script{Title: "T", Sections: []Section{{Heading: "H", Body: "1"}}}, errs: tt.errs}
			otherWriter := &fakeWriter{script: Script{Title: "Vom Anderen"}}
			var slept []time.Duration
			episodes, repository, profile := scriptEpisodes(
				map[string]ScriptWriter{"opencode": writer, "gemini": otherWriter}, "opencode", &slept)

			_, err := episodes.Create(User{ID: "alex"}, profile)

			assert.Equal(t, tt.wantCalls, writer.calls)
			assert.Equal(t, tt.wantSlept, slept)
			assert.Zero(t, otherWriter.calls, "no other Provider is asked")
			if tt.wantErr == "" {
				require.NoError(t, err)
				require.Len(t, repository.saved, 1)
				assert.Equal(t, "T", repository.saved[0].Script.Title)
				assert.Empty(t, repository.failed)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
			assert.Contains(t, err.Error(), "opencode")
			require.Len(t, repository.failed, 1)
			assert.Contains(t, repository.failures[0], "opencode")
			assert.Contains(t, repository.failures[0], tt.wantErr)
			assert.Empty(t, repository.saved)
		})
	}
}

func TestSourceNumbersOutsideTheContentItemsAreDropped(t *testing.T) {
	written := Script{Title: "T", Sections: []Section{
		{Heading: "Topic", Body: "Text", Sources: []int{0, 2, 3, 1, -1}},
		{Heading: "Closing", Body: "Bye"},
	}}
	episodes := testEpisodes(&fakeWriter{script: written})

	script, _, err := episodes.GenerateScript(CastProfile{Name: "Test"}, twoItems())

	require.NoError(t, err, "a wrong source number must not cost the whole Episode")
	assert.Equal(t, []int{2, 1}, script.Sections[0].Sources, "only the two existing items remain, in the written order")
	assert.Empty(t, script.Sections[1].Sources)
}
