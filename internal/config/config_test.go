package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/carterworks/podmaker/internal/tts"
)

func clearEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"PORT", "DATA_DIR", "PUBLIC_BASE_URL", "FEED_TOKEN",
		"PODCAST_TITLE", "PODCAST_DESCRIPTION", "PODCAST_AUTHOR",
		"PODCAST_EMAIL", "PODCAST_LANGUAGE", "PODCAST_CATEGORY", "YTDLP_PATH",
		"DEFUDDLE_PATH", "FFMPEG_PATH", "OPENROUTER_API_KEY", "TTS_LOCAL_URL", "TTS_LOCAL_MODEL",
	} {
		t.Setenv(key, "")
	}
}

func TestDefaultsAndTokenPersistence(t *testing.T) {
	clearEnv(t)
	t.Setenv("DATA_DIR", filepath.Join(t.TempDir(), "data"))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != "8080" || cfg.Title != "PodMaker" || cfg.Language != "en-us" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if len(cfg.Token) < 16 {
		t.Fatalf("token too short: %q", cfg.Token)
	}

	tokenPath := filepath.Join(cfg.DataDir, "feed-token")
	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatalf("token file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token mode = %o, want 600", info.Mode().Perm())
	}

	again, err := Load()
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if again.Token != cfg.Token {
		t.Fatalf("token changed: %q -> %q", cfg.Token, again.Token)
	}
}

func TestExplicitTokenAndBaseURL(t *testing.T) {
	clearEnv(t)
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("FEED_TOKEN", "my-secret-token")
	t.Setenv("PUBLIC_BASE_URL", "https://pod.example.com/")
	t.Setenv("PODCAST_TITLE", "My Show")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Token != "my-secret-token" {
		t.Fatalf("token = %q", cfg.Token)
	}
	if cfg.PublicBaseURL != "https://pod.example.com" {
		t.Fatalf("base URL = %q", cfg.PublicBaseURL)
	}
	if cfg.Title != "My Show" {
		t.Fatalf("title = %q", cfg.Title)
	}
}

func TestInvalidTokenAndBaseURL(t *testing.T) {
	clearEnv(t)
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("FEED_TOKEN", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "FEED_TOKEN") {
		t.Fatalf("expected token error, got %v", err)
	}

	t.Setenv("FEED_TOKEN", "valid-token")
	t.Setenv("PUBLIC_BASE_URL", "not a url")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "PUBLIC_BASE_URL") {
		t.Fatalf("expected base URL error, got %v", err)
	}

	t.Setenv("PUBLIC_BASE_URL", "https://example.com")
	t.Setenv("PORT", "not-a-port")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "PORT") {
		t.Fatalf("expected port error, got %v", err)
	}

	t.Setenv("PORT", "8080")
	t.Setenv("PUBLIC_BASE_URL", "https://example.com/?a=1")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "query") {
		t.Fatalf("expected query error, got %v", err)
	}
}

func TestSpeechEngines(t *testing.T) {
	clearEnv(t)
	t.Setenv("DATA_DIR", t.TempDir())

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Engines) != 0 || cfg.Defuddle != "defuddle" || cfg.FFmpeg != "ffmpeg" {
		t.Fatalf("defaults: engines=%+v defuddle=%q ffmpeg=%q", cfg.Engines, cfg.Defuddle, cfg.FFmpeg)
	}

	t.Setenv("OPENROUTER_API_KEY", "sk-or-test")
	t.Setenv("TTS_LOCAL_URL", "http://kokoro:8880/v1/")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Engines) != 2 {
		t.Fatalf("engines = %+v", cfg.Engines)
	}
	local, hosted := cfg.Engines[0].(tts.OpenAI), cfg.Engines[1].(tts.OpenAI)
	if local.ID != "local" || local.BaseURL != "http://kokoro:8880/v1" || local.DefaultModel != "kokoro" {
		t.Fatalf("local engine first = %+v", local)
	}
	if hosted.ID != "openrouter" || hosted.APIKey != "sk-or-test" {
		t.Fatalf("hosted engine = %+v", hosted)
	}

	t.Setenv("TTS_LOCAL_URL", "kokoro:8880")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "TTS_LOCAL_URL") {
		t.Fatalf("expected invalid TTS_LOCAL_URL error, got %v", err)
	}
}
