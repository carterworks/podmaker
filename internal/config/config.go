// Package config loads PodMaker's environment-based configuration and
// persists the private feed token on first run.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/carterworks/podmaker/internal/tts"
)

type Config struct {
	Port          string
	DataDir       string
	PublicBaseURL string
	Token         string
	Title         string
	Description   string
	Author        string
	Email         string
	Language      string
	Category      string
	YTDLP         string
	Defuddle      string
	FFmpeg        string
	// Engines lists speech engines in order of preference; the first is the
	// default for new feeds.
	Engines []tts.Engine
}

func Load() (Config, error) {
	dir := env("DATA_DIR", "./data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Config{}, fmt.Errorf("create data dir: %w", err)
	}

	token := strings.TrimSpace(os.Getenv("FEED_TOKEN"))
	if token == "" {
		var err error
		token, err = loadOrCreateToken(dir)
		if err != nil {
			return Config{}, err
		}
	} else if !validToken(token) {
		return Config{}, errors.New("FEED_TOKEN must be 8-128 characters of letters, numbers, '-' or '_'")
	}

	publicBase := strings.TrimRight(env("PUBLIC_BASE_URL", ""), "/")
	if publicBase != "" {
		u, err := url.Parse(publicBase)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Config{}, errors.New("PUBLIC_BASE_URL must be an absolute http:// or https:// URL")
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return Config{}, errors.New("PUBLIC_BASE_URL must not contain a query string or fragment")
		}
	}

	engines, err := speechEngines()
	if err != nil {
		return Config{}, err
	}

	port := env("PORT", "8080")
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return Config{}, errors.New("PORT must be a number between 1 and 65535")
	}

	return Config{
		Port:          port,
		DataDir:       dir,
		PublicBaseURL: publicBase,
		Token:         token,
		Title:         env("PODCAST_TITLE", "PodMaker"),
		Description:   env("PODCAST_DESCRIPTION", "A private podcast, collected from YouTube."),
		Author:        env("PODCAST_AUTHOR", "PodMaker"),
		Email:         env("PODCAST_EMAIL", ""),
		Language:      env("PODCAST_LANGUAGE", "en-us"),
		Category:      env("PODCAST_CATEGORY", "Technology"),
		YTDLP:         env("YTDLP_PATH", "yt-dlp"),
		Defuddle:      env("DEFUDDLE_PATH", "defuddle"),
		FFmpeg:        env("FFMPEG_PATH", "ffmpeg"),
		Engines:       engines,
	}, nil
}

// speechEngines puts a self-hosted engine first because it costs nothing
// per article; OpenRouter is only offered when there is a key to pay with.
func speechEngines() ([]tts.Engine, error) {
	var engines []tts.Engine
	if local := env("TTS_LOCAL_URL", ""); local != "" {
		u, err := url.Parse(local)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, errors.New("TTS_LOCAL_URL must be an absolute http:// or https:// URL, such as http://kokoro:8880/v1")
		}
		engines = append(engines, tts.Local(local, env("TTS_LOCAL_MODEL", "kokoro")))
	}
	if key := env("OPENROUTER_API_KEY", ""); key != "" {
		engines = append(engines, tts.OpenRouter(key))
	}
	return engines, nil
}

func loadOrCreateToken(dir string) (string, error) {
	path := filepath.Join(dir, "feed-token")
	data, err := os.ReadFile(path)
	if err == nil {
		token := strings.TrimSpace(string(data))
		if !validToken(token) {
			return "", fmt.Errorf("%s contains an invalid feed token", path)
		}
		return token, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read feed token: %w", err)
	}

	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate feed token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("save feed token: %w", err)
	}
	return token, nil
}

func validToken(token string) bool {
	if len(token) < 8 || len(token) > 128 {
		return false
	}
	for _, r := range token {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
