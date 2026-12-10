package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
)

func TestEvalLiveModelAccuracy(t *testing.T) {
	if os.Getenv("EVAL_LIVE") != "1" {
		t.Skip("set EVAL_LIVE=1 to run the live model eval")
	}

	threshold := minEvalAccuracy
	if raw := strings.TrimSpace(os.Getenv("EVAL_MIN_ACCURACY")); raw != "" {
		parsed, err := strconv.ParseFloat(raw, 64)
		if err != nil || parsed < 0 || parsed > 1 {
			t.Fatalf("EVAL_MIN_ACCURACY must be a number from 0 to 1, got %q", raw)
		}
		threshold = parsed
	}

	client := liveEvalAIClient(t)
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	today := time.Date(2026, time.November, 8, 10, 0, 0, 0, loc)
	aiContext := ai.Context{
		Categories: []string{
			"Makanan & Minuman", "Transportasi", "Belanja", "Tagihan & Utilitas",
			"Hiburan", "Kesehatan", "Gaji", "Freelance", "Pemasukan Lain",
		},
		Accounts: []string{"Cash"},
		Today:    today,
	}

	type categoryResult struct {
		total  int
		passed int
	}
	byCategory := make(map[string]*categoryResult)
	cases := loadEvalCases(t)
	for _, eval := range cases {
		stats := byCategory[eval.Kategori]
		if stats == nil {
			stats = &categoryResult{}
			byCategory[eval.Kategori] = stats
		}
		stats.total++

		var want expectation
		if err := json.Unmarshal(eval.Ekspektasi, &want); err != nil {
			t.Fatalf("%s: invalid ekspektasi: %v", eval.ID, err)
		}

		got, err := client.ExtractIntent(context.Background(), eval.Input, aiContext)
		if err != nil {
			t.Errorf("%s [%s]: model request failed: %v", eval.ID, eval.Kategori, err)
			continue
		}

		var problems []string
		if want.Kind != nil && got.Kind != *want.Kind {
			problems = append(problems, fmt.Sprintf("kind=%s want=%s", got.Kind, *want.Kind))
		}
		if want.Type != nil && got.Type != *want.Type {
			problems = append(problems, fmt.Sprintf("type=%s want=%s", got.Type, *want.Type))
		}
		if want.Amount != nil && got.Amount != *want.Amount {
			problems = append(problems, fmt.Sprintf("amount=%d want=%d", got.Amount, *want.Amount))
		}
		if want.Description != nil &&
			!strings.Contains(strings.ToLower(got.Description), strings.ToLower(*want.Description)) {
			problems = append(problems, fmt.Sprintf("description=%q does not contain %q", got.Description, *want.Description))
		}

		if len(problems) == 0 {
			stats.passed++
		} else {
			t.Errorf("%s [%s]: %s", eval.ID, eval.Kategori, strings.Join(problems, "; "))
		}
	}

	categories := make([]string, 0, len(byCategory))
	for category := range byCategory {
		categories = append(categories, category)
	}
	sort.Strings(categories)
	for _, category := range categories {
		stats := byCategory[category]
		accuracy := float64(stats.passed) / float64(stats.total)
		t.Logf("model eval %-24s kasus=%d lolos=%d gagal=%d akurasi=%.1f%%",
			category, stats.total, stats.passed, stats.total-stats.passed, accuracy*100)
		if accuracy < threshold {
			t.Errorf("model eval kategori %q akurasi %.1f%% di bawah ambang %.1f%%",
				category, accuracy*100, threshold*100)
		}
	}
}

func TestEvalLiveRealUserQuestions(t *testing.T) {
	if os.Getenv("EVAL_LIVE") != "1" {
		t.Skip("set EVAL_LIVE=1 to run the live model eval")
	}

	threshold := 0.8
	if raw := strings.TrimSpace(os.Getenv("EVAL_REAL_MIN_ACCURACY")); raw != "" {
		parsed, err := strconv.ParseFloat(raw, 64)
		if err != nil || parsed < 0 || parsed > 1 {
			t.Fatalf("EVAL_REAL_MIN_ACCURACY must be a number from 0 to 1, got %q", raw)
		}
		threshold = parsed
	}

	client := liveEvalAIClient(t)
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	aiContext := ai.Context{
		Categories: []string{
			"Makanan & Minuman", "Transportasi", "Belanja", "Tagihan & Utilitas",
			"Hiburan", "Kesehatan", "Gaji", "Freelance", "Pemasukan Lain",
		},
		Accounts: []string{"Cash"},
		Today:    time.Date(2026, time.December, 6, 10, 0, 0, 0, loc),
	}
	const realQuestionsPath = "../../../../docs/eval/ai-real-questions.jsonl"
	cases := loadEvalCasesFrom(t, realQuestionsPath)
	passed := 0
	for _, eval := range cases {
		var want expectation
		if err := json.Unmarshal(eval.Ekspektasi, &want); err != nil {
			t.Fatalf("%s: invalid ekspektasi: %v", eval.ID, err)
		}
		got, err := client.ExtractIntent(context.Background(), eval.Input, aiContext)
		if err != nil {
			t.Errorf("%s: model request failed: %v", eval.ID, err)
			continue
		}
		var problems []string
		if want.Kind != nil && got.Kind != *want.Kind {
			problems = append(problems, fmt.Sprintf("kind=%s want=%s", got.Kind, *want.Kind))
		}
		if want.Period != nil && got.Period != *want.Period {
			problems = append(problems, fmt.Sprintf("period=%s want=%s", got.Period, *want.Period))
		}
		if len(problems) == 0 {
			passed++
		} else {
			t.Errorf("%s: %s", eval.ID, strings.Join(problems, "; "))
		}
	}

	accuracy := float64(passed) / float64(len(cases))
	t.Logf("real finance questions: cases=%d passed=%d failed=%d accuracy=%.1f%%",
		len(cases), passed, len(cases)-passed, accuracy*100)
	if accuracy < threshold {
		t.Errorf("real-question accuracy %.1f%% is below threshold %.1f%%", accuracy*100, threshold*100)
	}
}

func liveEvalAIClient(t *testing.T) *ai.Client {
	t.Helper()
	apiKey := strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
	if apiKey == "" {
		t.Fatal("OPENAI_API_KEY is required when EVAL_LIVE=1")
	}

	baseURL := envOrDefault("OPENAI_BASE_URL", "https://api.openai.com/v1")
	model := envOrDefault("OPENAI_MODEL", "gpt-4o-mini")
	sessionID := envOrDefault("FISCA_AI_SESSION_ID", "fisca-assistant")
	timeoutSeconds := 20.0
	if raw := strings.TrimSpace(os.Getenv("AI_TIMEOUT_SECONDS")); raw != "" {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil {
			timeoutSeconds = parsed
		}
	}

	return ai.New(apiKey, baseURL, "", model, "", sessionID,
		time.Duration(timeoutSeconds*float64(time.Second)))
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
