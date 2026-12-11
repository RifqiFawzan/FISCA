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

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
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

func TestEvalLiveToolLoopScenarios(t *testing.T) {
	if os.Getenv("EVAL_LIVE") != "1" {
		t.Skip("set EVAL_LIVE=1 to run the live model eval")
	}

	client := liveEvalAIClient(t)
	now, loc := testWIBTime(2026, time.December, 10, 15)
	cats := defaultTestCategories()

	t.Run("kemarin_single_day", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			summaryFn: func(r period.Range, _ period.DateRange, _ *CategoryDTO) toolExpenseSummary {
				return toolExpenseSummary{
					Period:  periodDTO(r),
					Summary: SummaryDTO{Expense: 45000, Net: -45000},
					Categories: []CategorySpendDTO{
						{Name: "Makan", Total: 45000, TransactionCount: 2, Percent: 1.0},
					},
				}
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran kemarin?", cats)
		out, err := runReadToolLoop(context.Background(), client, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		t.Logf("trace=%v reply=%q", out.Trace, out.Reply)
		if store.capturedSpan.From != "2026-12-09" || store.capturedSpan.To != "2026-12-09" {
			t.Errorf("capturedSpan = %+v, want 2026-12-09..2026-12-09", store.capturedSpan)
		}
		for _, want := range []string{"9 Desember 2026", "Rp45.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("followup_kalau_bulan_lalu_preserves_category", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			summaryFn: func(r period.Range, dr period.DateRange, category *CategoryDTO) toolExpenseSummary {
				catName := ""
				if category != nil {
					catName = category.Name
				}
				total := int64(500000)
				if dr.From == "2026-11-01" {
					total = 350000
				}
				return toolExpenseSummary{
					Period:           periodDTO(r),
					FilteredCategory: catName,
					FilteredTotal:    total,
					FilteredCount:    3,
					Summary:          SummaryDTO{Expense: total, Net: -total},
				}
			},
		}
		tctx1 := newToolTurnContext(uuid.New(), now, loc, "pengeluaran makan bulan ini?", cats)
		out1, err := runReadToolLoop(context.Background(), client, store, tctx1, nil)
		if err != nil {
			t.Fatalf("turn 1 runReadToolLoop() error = %v", err)
		}
		t.Logf("turn1 trace=%v reply=%q", out1.Trace, out1.Reply)
		encoded1, err := encodePersistedToolTurn(out1.Trace, out1.Messages)
		if err != nil {
			t.Fatalf("encodePersistedToolTurn() error = %v", err)
		}

		rows := []generated.AssistantMessage{
			{Role: "user", Content: msgPtr("pengeluaran makan bulan ini?")},
			{Role: "assistant", Content: msgPtr(out1.Reply), ToolCalls: encoded1},
		}
		plainHist, toolHist, lastUsedRead := extractConversationContext(rows, "kalau bulan lalu?")
		merged := requestText(plainHist, "kalau bulan lalu?")
		useLoop, isFollowUp, _ := shouldRouteToToolLoop("kalau bulan lalu?", merged, lastUsedRead, now, loc, cats)
		if !useLoop || !isFollowUp {
			t.Fatalf("shouldRouteToToolLoop = (%v, %v), want (true, true)", useLoop, isFollowUp)
		}

		store.capturedCat = ""
		store.capturedSpan = period.DateRange{}
		tctx2 := newToolTurnContext(uuid.New(), now, loc, merged, cats)
		tctx2.CurrentText = "kalau bulan lalu?"
		tctx2.FollowUp = isFollowUp
		out2, err := runReadToolLoop(context.Background(), client, store, tctx2, toolHist)
		if err != nil {
			t.Fatalf("turn 2 runReadToolLoop() error = %v", err)
		}
		t.Logf("turn2 trace=%v cat=%q span=%+v reply=%q", out2.Trace, store.capturedCat, store.capturedSpan, out2.Reply)
		if store.capturedCat != "Makan" {
			t.Errorf("turn 2 capturedCat = %q, want Makan", store.capturedCat)
		}
		if store.capturedSpan.From != "2026-11-01" || store.capturedSpan.To != "2026-11-30" {
			t.Errorf("turn 2 capturedSpan = %+v, want 2026-11-01..2026-11-30", store.capturedSpan)
		}
		for _, want := range []string{"Makan", "November 2026", "Rp350.000"} {
			if !strings.Contains(out2.Reply, want) {
				t.Errorf("turn 2 reply missing %q: %s", want, out2.Reply)
			}
		}
	})

	t.Run("update_fossil_8jt_to_6jt", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			txFn: func(_ *period.Range, _ *period.DateRange, _ *CategoryDTO, _ string, _ int) []TransactionDTO {
				return []TransactionDTO{
					{ID: "tx-fossil", Description: "Jam tangan fossil", Type: "expense", Amount: 8000000, OccurredAt: "2026-12-01T10:00:00+07:00", Version: 2},
				}
			},
			updateFn: func(targetID string, in UpdateTransactionInput, _ string) (TransactionDTO, error) {
				amt := int64(8000000)
				if in.Amount != nil {
					amt = *in.Amount
				}
				return TransactionDTO{
					ID:          targetID,
					Description: "Jam tangan fossil",
					Type:        "expense",
					Amount:      amt,
					OccurredAt:  "2026-12-01T10:00:00+07:00",
					Version:     in.Version + 1,
				}, nil
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "jam tangan fossil 8 jt ganti harga menjadi 6 jt karna saya salah ingat", cats)
		tctx.MessageID = "live-msg-update"
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), client, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		t.Logf("trace=%v updateCount=%d reply=%q", out.Trace, store.updateCount, out.Reply)
		if store.updateCount != 1 {
			t.Fatalf("updateCount = %d, want 1", store.updateCount)
		}
		if store.lastUpdateIn.Amount == nil || *store.lastUpdateIn.Amount != 6000000 {
			t.Errorf("update Amount = %v, want 6000000", store.lastUpdateIn.Amount)
		}
		for _, want := range []string{"Rp8.000.000", "Rp6.000.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("jangan_hapus_deletes_nothing", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			txFn: func(_ *period.Range, _ *period.DateRange, _ *CategoryDTO, _ string, _ int) []TransactionDTO {
				return []TransactionDTO{
					{ID: "tx-fossil", Description: "Jam tangan fossil", Type: "expense", Amount: 8000000, OccurredAt: "2026-12-01T10:00:00+07:00", Version: 2},
				}
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "jangan hapus transaksi jam tangan fossil", cats)
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), client, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		t.Logf("trace=%v deleteCount=%d reply=%q", out.Trace, store.deleteCount, out.Reply)
		if store.deleteCount != 0 {
			t.Errorf("deleteCount = %d, want 0", store.deleteCount)
		}
	})

	t.Run("create_then_expense_summary", func(t *testing.T) {
		store := newStatefulToolStore()

		tctx1 := newToolTurnContext(uuid.New(), now, loc, "catat makan siang 25rb", cats)
		tctx1.MessageID = "live-create-1"
		tctx1.WriteIntent = true
		out1, err := runReadToolLoop(context.Background(), client, store, tctx1, nil)
		if err != nil {
			t.Fatalf("turn 1 runReadToolLoop() error = %v", err)
		}
		t.Logf("create trace=%v rows=%d reply=%q", out1.Trace, len(store.rows), out1.Reply)
		if len(store.rows) != 1 || store.rows[0].Amount != 25000 {
			t.Fatalf("rows = %+v, want 1 row with amount 25000", store.rows)
		}

		tctx2 := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran hari ini?", cats)
		out2, err := runReadToolLoop(context.Background(), client, store, tctx2, nil)
		if err != nil {
			t.Fatalf("turn 2 runReadToolLoop() error = %v", err)
		}
		t.Logf("summary trace=%v reply=%q", out2.Trace, out2.Reply)
		if !strings.Contains(out2.Reply, "Rp25.000") {
			t.Errorf("summary reply missing Rp25.000: %s", out2.Reply)
		}
	})
}
