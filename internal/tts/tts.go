// Package tts defines the speech engine interface narration depends on and
// its one implementation, a client for OpenAI's POST /audio/speech API.
// Self-hosted servers such as Kokoro-FastAPI speak it, and so do hosted
// services such as OpenRouter, so moving between them is configuration.
package tts

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PCM from both OpenRouter and Kokoro-FastAPI is 24 kHz, 16-bit
// little-endian, mono.
const (
	SampleRate     = 24000
	BytesPerSecond = SampleRate * 2
)

const (
	maxAttempts    = 3
	maxAudioBytes  = 256 << 20
	requestTimeout = 10 * time.Minute
)

// Engine turns text into speech. Synthesize must return raw PCM at
// SampleRate, 16-bit little-endian mono, so chunks can be joined, padded
// with silence, and timed exactly before one MP3 encode.
type Engine interface {
	Info() Info
	Synthesize(ctx context.Context, req Request) ([]byte, error)
	Models(ctx context.Context) ([]Model, error)
}

type Info struct {
	ID           string
	Name         string
	DefaultModel string
	DefaultVoice string
	// Concurrency is how many chunks may be synthesized at once. Hosted
	// engines scale out; a local engine is already using every core.
	Concurrency int
}

// OpenAI is a client for any server implementing OpenAI's speech API.
type OpenAI struct {
	ID           string
	Name         string
	BaseURL      string
	APIKey       string
	DefaultModel string
	DefaultVoice string
	Concurrency  int

	local      bool
	retryDelay time.Duration
}

func (e OpenAI) Info() Info {
	return Info{ID: e.ID, Name: e.Name, DefaultModel: e.DefaultModel, DefaultVoice: e.DefaultVoice, Concurrency: e.Concurrency}
}

// OpenRouter returns the hosted engine. Its catalog is public; the key is
// only needed to synthesize.
func OpenRouter(apiKey string) OpenAI {
	return OpenAI{
		ID:           "openrouter",
		Name:         "OpenRouter",
		BaseURL:      "https://openrouter.ai/api/v1",
		APIKey:       apiKey,
		DefaultModel: "hexgrad/kokoro-82m",
		DefaultVoice: "af_heart",
		Concurrency:  4,
	}
}

// Local returns a self-hosted OpenAI-compatible engine, for example
// Kokoro-FastAPI at http://kokoro:8880/v1.
func Local(baseURL, model string) OpenAI {
	return OpenAI{
		ID:           "local",
		Name:         "This server",
		BaseURL:      strings.TrimRight(baseURL, "/"),
		DefaultModel: model,
		DefaultVoice: "af_heart",
		Concurrency:  1,
		local:        true,
	}
}

type Request struct {
	Model string
	Voice string
	Input string
	Speed float64
}

type Model struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Voices []string `json:"voices"`
	// PricePerMillionChars is zero when the model is free, local, or priced
	// by audio tokens, which cannot be known before synthesis.
	PricePerMillionChars float64 `json:"pricePerMillionChars,omitempty"`
}

// Synthesize returns raw PCM for one chunk of text, retrying rate limits and
// server errors.
func (e OpenAI) Synthesize(ctx context.Context, req Request) ([]byte, error) {
	body := map[string]any{
		"model":           req.Model,
		"voice":           req.Voice,
		"input":           req.Input,
		"response_format": "pcm",
	}
	// Some hosted models reject the speed field outright, so only send it
	// when it changes something.
	if req.Speed != 0 && req.Speed != 1 {
		body["speed"] = req.Speed
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	delay := e.retryDelay
	if delay == 0 {
		delay = 2 * time.Second
	}
	for attempt := 1; ; attempt++ {
		pcm, retry, err := e.post(ctx, payload)
		if err == nil {
			return pcm, nil
		}
		if !retry || attempt == maxAttempts || ctx.Err() != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay *= 3
	}
}

func (e OpenAI) post(ctx context.Context, payload []byte) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.BaseURL+"/audio/speech", bytes.NewReader(payload))
	if err != nil {
		return nil, false, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	e.authorize(httpReq)

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, true, fmt.Errorf("%s: %w", e.label(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return nil, retry, fmt.Errorf("%s: %d %s", e.label(), resp.StatusCode, errorMessage(resp.Body))
	}
	pcm, err := io.ReadAll(io.LimitReader(resp.Body, maxAudioBytes+1))
	if err != nil {
		return nil, true, fmt.Errorf("%s: read audio: %w", e.label(), err)
	}
	if len(pcm) > maxAudioBytes {
		return nil, false, fmt.Errorf("%s: audio response is too large", e.label())
	}
	if len(pcm)%2 != 0 {
		return nil, true, fmt.Errorf("%s: truncated audio response", e.label())
	}
	return pcm, false, nil
}

// Models lists the speech models and voices the engine offers.
func (e OpenAI) Models(ctx context.Context) ([]Model, error) {
	if e.local {
		return e.localModels(ctx)
	}
	var doc struct {
		Data []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Pricing struct {
				Prompt     string `json:"prompt"`
				Completion string `json:"completion"`
			} `json:"pricing"`
			Voices []string `json:"supported_voices"`
		} `json:"data"`
	}
	if err := e.getJSON(ctx, "/models?output_modalities=speech", &doc); err != nil {
		return nil, err
	}
	models := make([]Model, 0, len(doc.Data))
	for _, m := range doc.Data {
		// Models without preset voices only clone a reference recording.
		if len(m.Voices) == 0 {
			continue
		}
		model := Model{ID: m.ID, Name: m.Name, Voices: m.Voices}
		if completion, _ := strconv.ParseFloat(m.Pricing.Completion, 64); completion == 0 {
			prompt, _ := strconv.ParseFloat(m.Pricing.Prompt, 64)
			model.PricePerMillionChars = prompt * 1e6
		}
		models = append(models, model)
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

func (e OpenAI) localModels(ctx context.Context) ([]Model, error) {
	var doc struct {
		Voices []voiceEntry `json:"voices"`
	}
	if err := e.getJSON(ctx, "/audio/voices", &doc); err != nil {
		return nil, err
	}
	voices := make([]string, 0, len(doc.Voices))
	for _, v := range doc.Voices {
		if v != "" {
			voices = append(voices, string(v))
		}
	}
	sort.Strings(voices)
	return []Model{{ID: e.DefaultModel, Name: e.DefaultModel, Voices: voices}}, nil
}

// voiceEntry accepts both voice list shapes Kokoro-FastAPI has served:
// plain IDs, and since v0.10 objects with an id and quality grades.
type voiceEntry string

func (v *voiceEntry) UnmarshalJSON(data []byte) error {
	var id string
	if err := json.Unmarshal(data, &id); err == nil {
		*v = voiceEntry(id)
		return nil
	}
	var obj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	*v = voiceEntry(obj.ID)
	return nil
}

func (e OpenAI) getJSON(ctx context.Context, path string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.BaseURL+path, nil)
	if err != nil {
		return err
	}
	e.authorize(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", e.label(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %d %s", e.label(), resp.StatusCode, errorMessage(resp.Body))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(v); err != nil {
		return fmt.Errorf("%s: parse response: %w", e.label(), err)
	}
	return nil
}

func (e OpenAI) authorize(req *http.Request) {
	if e.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.APIKey)
	}
}

func (e OpenAI) label() string {
	if e.Name != "" {
		return e.Name
	}
	if u, err := url.Parse(e.BaseURL); err == nil && u.Host != "" {
		return u.Host
	}
	return "speech engine"
}

// errorMessage pulls the human-readable part out of OpenAI-, OpenRouter- and
// FastAPI-style error bodies.
func errorMessage(body io.Reader) string {
	data, _ := io.ReadAll(io.LimitReader(body, 4096))
	var doc struct {
		Error  json.RawMessage `json:"error"`
		Detail json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(data, &doc) == nil {
		for _, raw := range []json.RawMessage{doc.Error, doc.Detail} {
			var nested struct {
				Message string `json:"message"`
			}
			var text string
			switch {
			case json.Unmarshal(raw, &nested) == nil && nested.Message != "":
				return shorten(nested.Message)
			case json.Unmarshal(raw, &text) == nil && text != "":
				return shorten(text)
			}
		}
	}
	if msg := shorten(string(data)); msg != "" {
		return msg
	}
	return "no details"
}

// shorten keeps engine errors readable; Kokoro lists every voice it has
// when one is missing.
func shorten(msg string) string {
	runes := []rune(strings.TrimSpace(msg))
	if len(runes) > 300 {
		return string(runes[:300]) + "…"
	}
	return string(runes)
}

// Duration is the playing time of PCM produced by an engine.
func Duration(pcm []byte) time.Duration {
	return time.Duration(len(pcm)) * time.Second / BytesPerSecond
}

// Silence returns d of PCM silence.
func Silence(d time.Duration) []byte {
	return make([]byte, int(d.Seconds()*SampleRate)*2)
}

// WAV wraps PCM in a RIFF header so browsers can play a voice preview.
func WAV(pcm []byte) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+len(pcm)))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, struct {
		ChunkSize            uint32
		Format, Channels     uint16
		Rate, ByteRate       uint32
		BlockAlign, BitDepth uint16
	}{16, 1, 1, SampleRate, BytesPerSecond, 2, 16})
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}
