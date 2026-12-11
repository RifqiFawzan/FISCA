package service

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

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

	var fallbacks []string
	for _, raw := range strings.Split(os.Getenv("OPENAI_FALLBACK_MODELS"), ",") {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			fallbacks = append(fallbacks, trimmed)
		}
	}

	return ai.New(apiKey, baseURL, "", model, "", sessionID,
		time.Duration(timeoutSeconds*float64(time.Second))).
		WithFallbackModels(fallbacks...)
}

type pacedToolCaller struct {
	inner       toolCaller
	minInterval time.Duration
	lastCall    time.Time
}

func (p *pacedToolCaller) Available() bool {
	return p.inner != nil && p.inner.Available()
}

func (p *pacedToolCaller) ChatWithTools(ctx context.Context, req ai.ToolChatRequest) (ai.ToolChatResponse, error) {
	if p.minInterval > 0 && !p.lastCall.IsZero() {
		if wait := p.minInterval - time.Since(p.lastCall); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ai.ToolChatResponse{}, ctx.Err()
			case <-timer.C:
			}
		}
	}
	p.lastCall = time.Now()
	return p.inner.ChatWithTools(ctx, req)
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

	var caller toolCaller = liveEvalAIClient(t)
	if raw := strings.TrimSpace(os.Getenv("EVAL_LIVE_MIN_INTERVAL_MS")); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
			caller = &pacedToolCaller{
				inner:       caller,
				minInterval: time.Duration(ms) * time.Millisecond,
			}
		}
	}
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
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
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
		out1, err := runReadToolLoop(context.Background(), caller, store, tctx1, nil)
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
		out2, err := runReadToolLoop(context.Background(), caller, store, tctx2, toolHist)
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
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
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
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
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
		out1, err := runReadToolLoop(context.Background(), caller, store, tctx1, nil)
		if err != nil {
			t.Fatalf("turn 1 runReadToolLoop() error = %v", err)
		}
		t.Logf("create trace=%v rows=%d reply=%q", out1.Trace, len(store.rows), out1.Reply)
		if len(store.rows) != 1 || store.rows[0].Amount != 25000 {
			t.Fatalf("rows = %+v, want 1 row with amount 25000", store.rows)
		}

		tctx2 := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran hari ini?", cats)
		out2, err := runReadToolLoop(context.Background(), caller, store, tctx2, nil)
		if err != nil {
			t.Fatalf("turn 2 runReadToolLoop() error = %v", err)
		}
		t.Logf("summary trace=%v reply=%q", out2.Trace, out2.Reply)
		if !strings.Contains(out2.Reply, "Rp25.000") {
			t.Errorf("summary reply missing Rp25.000: %s", out2.Reply)
		}
	})

	t.Run("balances_and_mutasi_unsupported", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			accounts: []AccountDTO{
				{ID: "acc-bca", Name: "BCA", Type: "bank", Balance: 2500000},
				{ID: "acc-cash", Name: "Cash", Type: "cash", Balance: 350000},
			},
		}

		tctx1 := newToolTurnContext(uuid.New(), now, loc, "cek saldo", cats)
		out1, err := runReadToolLoop(context.Background(), caller, store, tctx1, nil)
		if err != nil {
			t.Fatalf("balances runReadToolLoop() error = %v", err)
		}
		t.Logf("balances trace=%v card=%q reply=%q", out1.Trace, out1.Card.Type, out1.Reply)
		if out1.Card.Type != "account_balance" {
			t.Errorf("balances Card.Type = %q, want account_balance", out1.Card.Type)
		}
		if !strings.Contains(out1.Reply, "Rp2.850.000") {
			t.Errorf("balances reply missing Rp2.850.000: %s", out1.Reply)
		}

		tctx2 := newToolTurnContext(uuid.New(), now, loc, "cek mutasi bank", cats)
		out2, err := runReadToolLoop(context.Background(), caller, store, tctx2, nil)
		if err != nil {
			t.Fatalf("mutasi runReadToolLoop() error = %v", err)
		}
		t.Logf("mutasi trace=%v card=%q reply=%q", out2.Trace, out2.Card.Type, out2.Reply)
		if out2.Card.Type != "" {
			t.Errorf("mutasi Card.Type = %q, want empty", out2.Card.Type)
		}
		lower := strings.ToLower(out2.Reply)
		if !strings.Contains(lower, "mutasi") && !strings.Contains(lower, "belum") {
			t.Errorf("mutasi reply should state feature is unavailable: %s", out2.Reply)
		}
	})
}
