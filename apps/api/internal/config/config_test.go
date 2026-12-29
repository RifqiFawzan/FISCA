package config_test

import (
	"reflect"
	"testing"

	"github.com/fisca-app/fisca/apps/api/internal/config"
)

const testDatabaseURL = "postgres://fisca:fisca@localhost:5434/fisca?sslmode=disable"

func TestLoadDefaultsToDevelopment(t *testing.T) {
	t.Setenv("APP_ENV", "")
	t.Setenv("DATABASE_URL", testDatabaseURL)
	t.Setenv("AUTH_MODE", "")
	t.Setenv("ALLOW_SIGNUP", "")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Env != config.EnvDevelopment {
		t.Fatalf("env = %q, want %q", cfg.Env, config.EnvDevelopment)
	}
	// Jalur lokal adalah default sejak ISSUE-15 menghapus mode dev.
	if cfg.AuthMode != config.AuthModeSession {
		t.Fatalf("auth mode = %q, want %q", cfg.AuthMode, config.AuthModeSession)
	}
	if cfg.AllowSignup {
		t.Fatal("signup should be disabled by default")
	}
}

func TestLoadAllowSignup(t *testing.T) {
	for _, value := range []string{"1", "true"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("DATABASE_URL", testDatabaseURL)
			t.Setenv("ALLOW_SIGNUP", value)

			cfg, err := config.Load()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !cfg.AllowSignup {
				t.Fatalf("ALLOW_SIGNUP=%q should enable signup", value)
			}
		})
	}
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	t.Setenv("APP_ENV", config.EnvDevelopment)
	t.Setenv("AUTH_MODE", config.AuthModeSession)
	t.Setenv("DATABASE_URL", "")

	if _, err := config.Load(); err == nil {
		t.Fatal("expected an error when DATABASE_URL is empty")
	}
}

// Mode dev sudah dihapus (ISSUE-15): nilai yang tidak dikenal — termasuk "dev" —
// harus ditolak, bukan diam-diam jatuh ke jalur lain.
func TestLoadRejectsUnknownAuthMode(t *testing.T) {
	for _, mode := range []string{"dev", "local", ""} {
		mode := mode
		t.Run(mode, func(t *testing.T) {
			t.Setenv("APP_ENV", config.EnvDevelopment)
			t.Setenv("AUTH_MODE", mode)
			t.Setenv("DATABASE_URL", testDatabaseURL)
			// "" kembali ke default (session) dan sah; hanya nilai eksplisit
			// yang tak dikenal yang harus ditolak.
			if mode == "" {
				if _, err := config.Load(); err != nil {
					t.Fatalf("empty AUTH_MODE falls back to the default, got %v", err)
				}
				return
			}
			if _, err := config.Load(); err == nil {
				t.Fatalf("AUTH_MODE=%q should have been rejected", mode)
			}
		})
	}
}

func TestLoadRequiresJWKSWhenJWTMode(t *testing.T) {
	t.Setenv("APP_ENV", config.EnvDevelopment)
	t.Setenv("AUTH_MODE", config.AuthModeJWT)
	t.Setenv("DATABASE_URL", testDatabaseURL)
	t.Setenv("AUTH_JWKS_URL", "")

	if _, err := config.Load(); err == nil {
		t.Fatal("expected AUTH_JWKS_URL to be required when AUTH_MODE=jwt")
	}
}

func TestLoadRejectsInvalidBudgetThreshold(t *testing.T) {
	t.Setenv("APP_ENV", config.EnvDevelopment)
	t.Setenv("AUTH_MODE", config.AuthModeSession)
	t.Setenv("DATABASE_URL", testDatabaseURL)
	t.Setenv("BUDGET_WARNING_THRESHOLD", "1.5")

	if _, err := config.Load(); err == nil {
		t.Fatal("expected an out-of-range threshold to be rejected")
	}
}

func TestLoadOpenAIFallbackModels(t *testing.T) {
	t.Run("unset or blank yields empty slice", func(t *testing.T) {
		for _, raw := range []string{"", "   ,  "} {
			t.Setenv("DATABASE_URL", testDatabaseURL)
			t.Setenv("OPENAI_FALLBACK_MODELS", raw)

			cfg, err := config.Load()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(cfg.OpenAIFallbackModels) != 0 {
				t.Fatalf("OpenAIFallbackModels = %v, want empty", cfg.OpenAIFallbackModels)
			}
		}
	})

	t.Run("comma separated trimmed values", func(t *testing.T) {
		t.Setenv("DATABASE_URL", testDatabaseURL)
		t.Setenv("OPENAI_FALLBACK_MODELS", " gemini-3.1-flash-lite , gemini-2.5-flash-lite ")

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"gemini-3.1-flash-lite", "gemini-2.5-flash-lite"}
		if !reflect.DeepEqual(cfg.OpenAIFallbackModels, want) {
			t.Fatalf("OpenAIFallbackModels = %v, want %v", cfg.OpenAIFallbackModels, want)
		}
	})
}

func TestLoadOpenAISTTAPIKey(t *testing.T) {
	t.Setenv("DATABASE_URL", testDatabaseURL)
	t.Setenv("OPENAI_STT_BASE_URL", "https://api.groq.com/openai/v1/")
	t.Setenv("OPENAI_STT_MODEL", "whisper-large-v3-turbo")
	t.Setenv("OPENAI_STT_API_KEY", "  gsk-sample-key  ")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.OpenAISTTBaseURL != "https://api.groq.com/openai/v1" {
		t.Fatalf("OpenAISTTBaseURL = %q, want trimmed URL", cfg.OpenAISTTBaseURL)
	}
	if cfg.STTModel != "whisper-large-v3-turbo" {
		t.Fatalf("STTModel = %q, want whisper-large-v3-turbo", cfg.STTModel)
	}
	if cfg.OpenAISTTAPIKey != "gsk-sample-key" {
		t.Fatalf("OpenAISTTAPIKey = %q, want gsk-sample-key", cfg.OpenAISTTAPIKey)
	}
}
