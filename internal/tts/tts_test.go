package tts

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSynthesizeSendsOpenAISpeechRequest(t *testing.T) {
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/audio/speech" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		auth = r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte{1, 0, 2, 0})
	}))
	defer srv.Close()

	e := OpenAI{BaseURL: srv.URL + "/v1", APIKey: "secret"}
	pcm, err := e.Synthesize(context.Background(), Request{Model: "m", Voice: "v", Input: "Hello.", Speed: 1.25})
	if err != nil {
		t.Fatal(err)
	}
	if len(pcm) != 4 || auth != "Bearer secret" {
		t.Fatalf("pcm=%v auth=%q", pcm, auth)
	}
	if got["model"] != "m" || got["voice"] != "v" || got["input"] != "Hello." ||
		got["response_format"] != "pcm" || got["speed"] != 1.25 {
		t.Fatalf("request = %v", got)
	}
}

func TestSynthesizeOmitsDefaultSpeedAndMissingKey(t *testing.T) {
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte{0, 0})
	}))
	defer srv.Close()

	if _, err := (OpenAI{BaseURL: srv.URL}).Synthesize(context.Background(), Request{Model: "m", Voice: "v", Input: "Hi.", Speed: 1}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["speed"]; ok || auth != "" {
		t.Fatalf("request = %v auth = %q", got, auth)
	}
}

func TestSynthesizeRetriesTransientFailures(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		w.Write([]byte{0, 0})
	}))
	defer srv.Close()

	e := OpenAI{BaseURL: srv.URL, retryDelay: time.Millisecond}
	if _, err := e.Synthesize(context.Background(), Request{Input: "Hi."}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestSynthesizeDoesNotRetryClientErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, `{"error":{"message":"voice not found"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	e := OpenAI{Name: "Local", BaseURL: srv.URL, retryDelay: time.Millisecond}
	_, err := e.Synthesize(context.Background(), Request{Input: "Hi."})
	if err == nil || !strings.Contains(err.Error(), "voice not found") || !strings.Contains(err.Error(), "400") {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestSynthesizeRejectsOddPCM(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte{1, 2, 3})
	}))
	defer srv.Close()
	if _, err := (OpenAI{BaseURL: srv.URL, retryDelay: time.Millisecond}).Synthesize(context.Background(), Request{Input: "Hi."}); err == nil {
		t.Fatal("expected error for truncated PCM")
	}
}

func TestOpenRouterModelsListSpeechModelsWithVoicesAndPrices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models" || r.URL.Query().Get("output_modalities") != "speech" {
			t.Errorf("unexpected request %s", r.URL)
		}
		w.Write([]byte(`{"data":[
			{"id":"hexgrad/kokoro-82m","name":"Kokoro 82M","pricing":{"prompt":"0.00000062","completion":"0"},"supported_voices":["af_heart","am_adam"]},
			{"id":"google/gemini-tts","name":"Gemini TTS","pricing":{"prompt":"0.0000005","completion":"0.000009"},"supported_voices":["Kore"]},
			{"id":"fish/clone-only","name":"Clone only","pricing":{"prompt":"0.00001"},"supported_voices":[]}
		]}`))
	}))
	defer srv.Close()

	e := OpenRouter("key")
	e.BaseURL = srv.URL + "/api/v1"
	models, err := e.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %+v", models)
	}
	if models[0].ID != "google/gemini-tts" || models[0].PricePerMillionChars != 0 {
		t.Fatalf("token-priced model = %+v", models[0])
	}
	k := models[1]
	if k.ID != "hexgrad/kokoro-82m" || len(k.Voices) != 2 || k.PricePerMillionChars < 0.619 || k.PricePerMillionChars > 0.621 {
		t.Fatalf("kokoro = %+v", k)
	}
}

func TestLocalModelsListServerVoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/voices" {
			t.Errorf("unexpected request %s", r.URL)
		}
		w.Write([]byte(`{"voices":["am_adam","af_heart"]}`))
	}))
	defer srv.Close()

	models, err := Local(srv.URL+"/v1", "kokoro").Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "kokoro" || strings.Join(models[0].Voices, ",") != "af_heart,am_adam" {
		t.Fatalf("models = %+v", models)
	}
}

func TestWAVWrapsPCM(t *testing.T) {
	wav := WAV([]byte{1, 0, 2, 0})
	if len(wav) != 48 || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("header = %q", wav[:12])
	}
	if rate := binary.LittleEndian.Uint32(wav[24:28]); rate != SampleRate {
		t.Fatalf("rate = %d", rate)
	}
	if size := binary.LittleEndian.Uint32(wav[40:44]); size != 4 {
		t.Fatalf("data size = %d", size)
	}
}

func TestDuration(t *testing.T) {
	if d := Duration(make([]byte, BytesPerSecond*3/2)); d != 1500*time.Millisecond {
		t.Fatalf("duration = %v", d)
	}
}

func TestLocalModelsAcceptVoiceObjects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"voices":[{"id":"af_heart","name":"af_heart","overall_grade":"A"},{"id":"am_adam","name":"am_adam"},"bf_emma"]}`))
	}))
	defer srv.Close()

	models, err := Local(srv.URL, "kokoro").Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(models[0].Voices, ","); got != "af_heart,am_adam,bf_emma" {
		t.Fatalf("voices = %q", got)
	}
}

func TestErrorMessagesAreCapped(t *testing.T) {
	long := `{"detail":{"error":"validation_error","message":"Voice 'nope' not found. Available voices: ` + strings.Repeat("af_voice, ", 60) + `"}}`
	msg := errorMessage(strings.NewReader(long))
	if !strings.HasPrefix(msg, "Voice 'nope' not found.") || len([]rune(msg)) > 301 {
		t.Fatalf("message (%d runes) = %.80q", len([]rune(msg)), msg)
	}
}
