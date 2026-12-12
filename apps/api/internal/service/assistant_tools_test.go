package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

type scriptedToolStep func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse

type mockToolCaller struct {
	t     *testing.T
	steps []scriptedToolStep
	calls int
}

func (m *mockToolCaller) Available() bool { return true }

func (m *mockToolCaller) ChatWithTools(_ context.Context, req ai.ToolChatRequest) (ai.ToolChatResponse, error) {
	if m.calls >= len(m.steps) {
		m.t.Fatalf("unexpected ChatWithTools call #%d (only %d scripted)", m.calls+1, len(m.steps))
	}
	step := m.steps[m.calls]
	m.calls++
	return step(m.t, req), nil
}

type fakeReadToolStore struct {
	categories        []CategoryDTO
	accounts          []AccountDTO
	summaryFn         func(r period.Range, dr period.DateRange, category *CategoryDTO) toolExpenseSummary
	txFn              func(r *period.Range, dr *period.DateRange, category *CategoryDTO, query string, limit int) []TransactionDTO
	budgetStatusFn    func(periodRaw string) toolBudgetStatusData
	unpaidInvoicesFn  func(direction string) []InvoiceDTO
	forecastFn        func() CashFlowForecastDTO
	compareFn         func(periodRaw string) toolSpendingComparison
	largestFn         func(periodRaw, txType string, category *CategoryDTO, limit int) LargestTransactionsDTO
	unusualFn         func(periodRaw string, category *CategoryDTO) UnusualSpendingDTO
	burnRateFn        func() BurnRateDTO
	healthFn          func() FinancialHealthDTO
	alertsFn          func() AlertsSummaryDTO
	createProposalFn  func(in CreateProposalInput, requestID string) (BudgetProposalDTO, error)
	createFn          func(in CreateTransactionInput, requestID string) (TransactionDTO, []Warning, error)
	deleteFn          func(targetID, reason, requestID string) (TransactionDTO, error)
	updateFn          func(targetID string, in UpdateTransactionInput, requestID string) (TransactionDTO, error)
	capturedLim       int
	capturedCat       string
	capturedQuery     string
	capturedSpan      period.DateRange
	capturedPeriod    string
	capturedDirection string
	capturedTxType    string
	createCount       int
	deleteCount       int
	updateCount       int
	proposalCount     int
	lastRequestID     string
	lastCreateIn      CreateTransactionInput
	lastUpdateIn      UpdateTransactionInput
	lastProposalIn    CreateProposalInput
	executedWrites    map[string]TransactionDTO
	executedProposals map[string]BudgetProposalDTO
}

func (f *fakeReadToolStore) ListCategories(_ context.Context) ([]CategoryDTO, error) {
	return f.categories, nil
}

func (f *fakeReadToolStore) ListAccounts(_ context.Context) ([]AccountDTO, error) {
	if len(f.accounts) > 0 {
		return f.accounts, nil
	}
	return []AccountDTO{
		{ID: "acc-cash", Name: "Cash", Type: "cash"},
		{ID: "acc-bca", Name: "BCA", Type: "bank"},
	}, nil
}

func (f *fakeReadToolStore) CreateTransaction(_ context.Context, in CreateTransactionInput, requestID string) (TransactionDTO, []Warning, bool, error) {
	if f.executedWrites == nil {
		f.executedWrites = make(map[string]TransactionDTO)
	}
	if prev, ok := f.executedWrites[requestID]; ok {
		return prev, nil, true, nil
	}
	f.createCount++
	f.lastRequestID = requestID
	f.lastCreateIn = in
	var (
		out      TransactionDTO
		warnings []Warning
		err      error
	)
	if f.createFn != nil {
		out, warnings, err = f.createFn(in, requestID)
		if err != nil {
			return TransactionDTO{}, nil, false, err
		}
	} else {
		occ := time.Now().UTC().Format(time.RFC3339)
		if in.OccurredAt != nil {
			occ = in.OccurredAt.UTC().Format(time.RFC3339)
		}
		out = TransactionDTO{
			ID:          fmt.Sprintf("tx-created-%d", f.createCount),
			Type:        in.Type,
			Amount:      in.Amount,
			Description: in.Description,
			OccurredAt:  occ,
			Status:      "active",
			Version:     1,
		}
	}
	f.executedWrites[requestID] = out
	return out, warnings, false, nil
}

func (f *fakeReadToolStore) ExpenseSummary(_ context.Context, r period.Range, dr period.DateRange, category *CategoryDTO) (toolExpenseSummary, error) {
	f.capturedSpan = dr
	if category != nil {
		f.capturedCat = category.Name
	}
	if f.summaryFn != nil {
		return f.summaryFn(r, dr, category), nil
	}
	return toolExpenseSummary{Period: periodDTO(r)}, nil
}

func (f *fakeReadToolStore) ListTransactions(_ context.Context, r *period.Range, dr *period.DateRange, category *CategoryDTO, query string, limit int) ([]TransactionDTO, error) {
	if dr != nil {
		f.capturedSpan = *dr
	}
	f.capturedLim = limit
	f.capturedQuery = query
	if category != nil {
		f.capturedCat = category.Name
	}
	if f.txFn != nil {
		return f.txFn(r, dr, category, query, limit), nil
	}
	return nil, nil
}

func (f *fakeReadToolStore) BudgetStatus(_ context.Context, periodRaw string) (toolBudgetStatusData, error) {
	f.capturedPeriod = periodRaw
	if f.budgetStatusFn != nil {
		return f.budgetStatusFn(periodRaw), nil
	}
	return toolBudgetStatusData{PeriodLabel: periodRaw}, nil
}

func (f *fakeReadToolStore) ListUnpaidInvoices(_ context.Context, direction string) ([]InvoiceDTO, error) {
	f.capturedDirection = direction
	if f.unpaidInvoicesFn != nil {
		return f.unpaidInvoicesFn(direction), nil
	}
	return nil, nil
}

func (f *fakeReadToolStore) CashFlowForecast(_ context.Context) (CashFlowForecastDTO, error) {
	if f.forecastFn != nil {
		return f.forecastFn(), nil
	}
	return CashFlowForecastDTO{}, nil
}

func (f *fakeReadToolStore) CompareSpending(_ context.Context, periodRaw string) (toolSpendingComparison, error) {
	f.capturedPeriod = periodRaw
	if f.compareFn != nil {
		return f.compareFn(periodRaw), nil
	}
	return toolSpendingComparison{}, nil
}

func (f *fakeReadToolStore) LargestTransactions(_ context.Context, periodRaw, txType string, category *CategoryDTO, limit int) (LargestTransactionsDTO, error) {
	f.capturedPeriod = periodRaw
	f.capturedTxType = txType
	f.capturedLim = limit
	if category != nil {
		f.capturedCat = category.Name
	}
	if f.largestFn != nil {
		return f.largestFn(periodRaw, txType, category, limit), nil
	}
	return LargestTransactionsDTO{}, nil
}

func (f *fakeReadToolStore) UnusualSpending(_ context.Context, periodRaw string, category *CategoryDTO) (UnusualSpendingDTO, error) {
	f.capturedPeriod = periodRaw
	if category != nil {
		f.capturedCat = category.Name
	}
	if f.unusualFn != nil {
		return f.unusualFn(periodRaw, category), nil
	}
	return UnusualSpendingDTO{}, nil
}

func (f *fakeReadToolStore) BurnRate(_ context.Context) (BurnRateDTO, error) {
	if f.burnRateFn != nil {
		return f.burnRateFn(), nil
	}
	return BurnRateDTO{}, nil
}

func (f *fakeReadToolStore) FinancialHealth(_ context.Context) (FinancialHealthDTO, error) {
	if f.healthFn != nil {
		return f.healthFn(), nil
	}
	return FinancialHealthDTO{}, nil
}

func (f *fakeReadToolStore) Alerts(_ context.Context) (AlertsSummaryDTO, error) {
	if f.alertsFn != nil {
		return f.alertsFn(), nil
	}
	return AlertsSummaryDTO{}, nil
}

func (f *fakeReadToolStore) DeleteTransaction(_ context.Context, targetID, reason, requestID string) (TransactionDTO, bool, error) {
	if f.executedWrites == nil {
		f.executedWrites = make(map[string]TransactionDTO)
	}
	if prev, ok := f.executedWrites[requestID]; ok {
		return prev, true, nil
	}
	f.deleteCount++
	f.lastRequestID = requestID
	var (
		out TransactionDTO
		err error
	)
	if f.deleteFn != nil {
		out, err = f.deleteFn(targetID, reason, requestID)
		if err != nil {
			return TransactionDTO{}, false, err
		}
	}
	f.executedWrites[requestID] = out
	return out, false, nil
}

func (f *fakeReadToolStore) UpdateTransaction(_ context.Context, targetID string, in UpdateTransactionInput, requestID string) (TransactionDTO, bool, error) {
	if f.executedWrites == nil {
		f.executedWrites = make(map[string]TransactionDTO)
	}
	if prev, ok := f.executedWrites[requestID]; ok {
		return prev, true, nil
	}
	f.updateCount++
	f.lastRequestID = requestID
	f.lastUpdateIn = in
	var (
		out TransactionDTO
		err error
	)
	if f.updateFn != nil {
		out, err = f.updateFn(targetID, in, requestID)
		if err != nil {
			return TransactionDTO{}, false, err
		}
	}
	f.executedWrites[requestID] = out
	return out, false, nil
}

func (f *fakeReadToolStore) CreateBudgetProposal(_ context.Context, in CreateProposalInput, requestID string) (BudgetProposalDTO, bool, error) {
	if f.executedProposals == nil {
		f.executedProposals = make(map[string]BudgetProposalDTO)
	}
	if prev, ok := f.executedProposals[requestID]; ok {
		return prev, true, nil
	}
	f.proposalCount++
	f.lastRequestID = requestID
	f.lastProposalIn = in
	var (
		out BudgetProposalDTO
		err error
	)
	if f.createProposalFn != nil {
		out, err = f.createProposalFn(in, requestID)
		if err != nil {
			return BudgetProposalDTO{}, false, err
		}
	} else {
		changesJSON, _ := json.Marshal(in.Changes)
		out = BudgetProposalDTO{
			ID:        fmt.Sprintf("prop-%d", f.proposalCount),
			BudgetID:  in.BudgetID,
			Status:    "pending",
			Changes:   changesJSON,
			Rationale: in.Rationale,
		}
	}
	f.executedProposals[requestID] = out
	return out, false, nil
}

func toolCallResponse(id, name string, args any) ai.ToolChatResponse {
	raw, _ := json.Marshal(args)
	tc := ai.ToolCall{
		ID:   id,
		Type: "function",
		Function: ai.ToolCallFunction{
			Name:      name,
			Arguments: string(raw),
		},
	}
	return ai.ToolChatResponse{
		Message: ai.ToolMessage{
			Role:      "assistant",
			ToolCalls: []ai.ToolCall{tc},
		},
		ToolCalls: []ai.ToolCall{tc},
	}
}

func testWIBTime(year int, month time.Month, day, hour int) (time.Time, *time.Location) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		loc = period.Location("")
	}
	return time.Date(year, month, day, hour, 0, 0, 0, loc), loc
}

func defaultTestCategories() []CategoryDTO {
	return []CategoryDTO{
		{ID: "cat-makan", Name: "Makan", Kind: "expense"},
		{ID: "cat-trans", Name: "Transportasi", Kind: "expense"},
		{ID: "cat-gaji", Name: "Gaji", Kind: "income"},
	}
}

func TestReadToolLoopKemarinRejectAndRetry(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		summaryFn: func(r period.Range, dr period.DateRange, _ *CategoryDTO) toolExpenseSummary {
			return toolExpenseSummary{
				Period:  periodDTO(r),
				Summary: SummaryDTO{Income: 0, Expense: 45000, Net: -45000},
				Categories: []CategorySpendDTO{
					{Name: "Makan", Total: 45000, Percent: 1.0},
				},
			}
		},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "get_expense_summary", map[string]any{
					"from": "2026-12-04",
					"to":   "2026-12-10",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if last.Role != "tool" || last.ToolCallID != "tc_1" {
					t.Fatalf("expected tool rejection message, got %+v", last)
				}
				if !strings.Contains(last.Content, `"ok":false`) || !strings.Contains(last.Content, "2026-12-09 s/d 2026-12-09") {
					t.Fatalf("unexpected rejection payload: %s", last.Content)
				}
				return toolCallResponse("tc_2", "get_expense_summary", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, `"ok":true`) || !strings.Contains(last.Content, `"resultId":"res_1"`) {
					t.Fatalf("expected ok tool result, got %s", last.Content)
				}
				return toolCallResponse("tc_3", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Berikut ringkasan pengeluaranmu.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran kemarin?", nil)
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if store.capturedSpan.From != "2026-12-09" || store.capturedSpan.To != "2026-12-09" {
		t.Errorf("store captured range = %+v, want 2026-12-09..2026-12-09", store.capturedSpan)
	}
	for _, want := range []string{"Berikut ringkasan pengeluaranmu.", "9 Desember 2026", "Rp45.000", "Makan"} {
		if !strings.Contains(out.Reply, want) {
			t.Errorf("reply missing %q: %s", want, out.Reply)
		}
	}
	if out.Card.Type != "financial_summary" {
		t.Errorf("card type = %q, want financial_summary", out.Card.Type)
	}
	traceJoined := strings.Join(out.Trace, ",")
	for _, wantTrace := range []string{"tool:get_expense_summary:rejected", "tool:get_expense_summary", "tool:finish"} {
		if !strings.Contains(traceJoined, wantTrace) {
			t.Errorf("trace %q missing %q", traceJoined, wantTrace)
		}
	}
}

func TestReadToolLoopGuardRequiresReadBeforeFinish(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		summaryFn: func(r period.Range, _ period.DateRange, _ *CategoryDTO) toolExpenseSummary {
			return toolExpenseSummary{
				Period:  periodDTO(r),
				Summary: SummaryDTO{Income: 0, Expense: 120000, Net: -120000},
			}
		},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_finish_early", "finish", map[string]any{
					"resultIds": []string{},
					"note":      "Total pengeluaranmu Rp999.000.",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				if len(req.Messages) < 2 {
					t.Fatalf("expected tool reply + user prompt, got %d messages", len(req.Messages))
				}
				toolMsg := req.Messages[len(req.Messages)-2]
				userMsg := req.Messages[len(req.Messages)-1]
				if toolMsg.Role != "tool" || toolMsg.ToolCallID != "tc_finish_early" {
					t.Errorf("expected tool response before user reminder, got %+v", toolMsg)
				}
				if userMsg.Role != "user" || userMsg.Content != "Panggil tool baca dulu sebelum menjawab." {
					t.Errorf("expected read guard user prompt, got %+v", userMsg)
				}
				return toolCallResponse("tc_read", "get_expense_summary", map[string]any{
					"from": "2026-12-01",
					"to":   "2026-12-31",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_finish_real", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Ringkasan pengeluaranmu siap.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran bulan ini?", nil)
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if strings.Contains(out.Reply, "999.000") {
		t.Errorf("reply leaked hallucinated figure: %s", out.Reply)
	}
	if !strings.Contains(out.Reply, "Rp120.000") || !strings.Contains(out.Reply, "Desember 2026") {
		t.Errorf("reply missing backend summary: %s", out.Reply)
	}
	if !strings.Contains(strings.Join(out.Trace, ","), "guard:require_read_retry") {
		t.Errorf("trace missing guard:require_read_retry: %v", out.Trace)
	}
}

func TestReadToolLoopDropsFabricatedResultIDs(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{categories: defaultTestCategories()}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "get_expense_summary", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "finish", map[string]any{
					"resultIds": []string{"fake_999"},
					"note":      "Total Rp777.000.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran kemarin?", nil)
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if !strings.Contains(out.Reply, "belum menemukan datanya") {
		t.Errorf("expected safe fallback reply, got %q", out.Reply)
	}
	if out.Card.Type != "clarification" || !out.Card.NeedsReply {
		t.Errorf("expected clarification card, got %+v", out.Card)
	}
}

func TestReadToolLoopSanitizesNumbersInFinishNote(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		summaryFn: func(r period.Range, _ period.DateRange, _ *CategoryDTO) toolExpenseSummary {
			return toolExpenseSummary{
				Period:  periodDTO(r),
				Summary: SummaryDTO{Expense: 50000, Net: -50000},
			}
		},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "get_expense_summary", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Pengeluaranmu Rp999.000 kemarin.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran kemarin?", nil)
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if strings.Contains(out.Reply, "999.000") {
		t.Errorf("note with ungrounded number should be stripped: %s", out.Reply)
	}
	if !strings.Contains(out.Reply, "Rp50.000") {
		t.Errorf("reply missing rendered backend number Rp50.000: %s", out.Reply)
	}
}

func TestReadToolLoopAskUserClarification(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{categories: defaultTestCategories()}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "finish", map[string]any{
					"resultIds": []string{},
					"note":      "",
					"askUser":   "Untuk periode kapan?",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "pengeluaran berapa?", nil)
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if out.Reply != "Untuk periode kapan?" {
		t.Errorf("reply = %q, want %q", out.Reply, "Untuk periode kapan?")
	}
	if out.Card.Type != "clarification" || !out.Card.NeedsReply {
		t.Errorf("card = %+v, want clarification NeedsReply=true", out.Card)
	}
}

func TestReadToolLoopListTransactionsPopulatesObservedAndCapsLimit(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	makan := "Makan"
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		txFn: func(_ *period.Range, _ *period.DateRange, _ *CategoryDTO, _ string, _ int) []TransactionDTO {
			return []TransactionDTO{
				{ID: "tx-1", Description: "Nasi Goreng", Type: "expense", Amount: 25000, CategoryName: &makan, OccurredAt: "2026-12-08T12:00:00+07:00"},
				{ID: "tx-2", Description: "Kopi Susu", Type: "expense", Amount: 20000, CategoryName: &makan, OccurredAt: "2026-12-09T09:00:00+07:00"},
			}
		},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "list_transactions", map[string]any{
					"from":     "2026-12-04",
					"to":       "2026-12-10",
					"category": "Makan",
					"limit":    200,
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Ini daftar transaksimu.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "daftar transaksi makan 7 hari terakhir", nil)
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if store.capturedLim != maxToolTxLimit {
		t.Errorf("limit = %d, want clamped %d", store.capturedLim, maxToolTxLimit)
	}
	if store.capturedCat != "Makan" {
		t.Errorf("category = %q, want Makan", store.capturedCat)
	}
	if _, ok := tctx.Observed["tx-1"]; !ok {
		t.Errorf("Observed missing tx-1")
	}
	if _, ok := tctx.Observed["tx-2"]; !ok {
		t.Errorf("Observed missing tx-2")
	}
	if out.Card.Type != "historical_search" {
		t.Errorf("card type = %q, want historical_search", out.Card.Type)
	}
	for _, want := range []string{"Ini daftar transaksimu.", "Nasi Goreng", "2026-12-08", "Kopi Susu", "2026-12-09", "Rp45.000", "4-10 Desember 2026"} {
		if !strings.Contains(out.Reply, want) {
			t.Errorf("reply missing %q: %s", want, out.Reply)
		}
	}
}

func TestReadToolLoopUnknownCategoryRejectsWithAvailableList(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		summaryFn: func(r period.Range, _ period.DateRange, category *CategoryDTO) toolExpenseSummary {
			return toolExpenseSummary{
				Period:           periodDTO(r),
				FilteredCategory: category.Name,
				FilteredTotal:    75000,
				FilteredCount:    3,
				Summary:          SummaryDTO{Expense: 75000, Net: -75000},
			}
		},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "get_expense_summary", map[string]any{
					"from":     "2026-12-01",
					"to":       "2026-12-31",
					"category": "Hiburan Malam",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, `"ok":false`) || !strings.Contains(last.Content, "Makan") {
					t.Fatalf("expected unknown category rejection listing Makan, got %s", last.Content)
				}
				if strings.Contains(last.Content, "Gaji") {
					t.Fatalf("expense summary category rejection should not list income category Gaji: %s", last.Content)
				}
				return toolCallResponse("tc_2", "get_expense_summary", map[string]any{
					"from":     "2026-12-01",
					"to":       "2026-12-31",
					"category": "Makan",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_3", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Berikut totalnya.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "pengeluaran bulan ini kategori hiburan malam", nil)
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if !strings.Contains(out.Reply, "Rp75.000") || !strings.Contains(out.Reply, "3 transaksi") {
		t.Errorf("reply = %q, want Rp75.000 (3 transaksi)", out.Reply)
	}
}

func TestIsReadToolDataQuestionRoutingBoundary(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		// Positive cases: read-tool data questions
		{text: "berapa pengeluaran kemarin?", want: true},
		{text: "total pengeluaran makan bulan ini", want: true},
		{text: "pengeluaran 7 hari terakhir", want: true},
		{text: "pengeluaran berapa?", want: true},
		{text: "daftar transaksi bulan ini", want: true},
		{text: "riwayat transaksi makan kemarin", want: true},
		{text: "lihat transaksi hari ini", want: true},
		{text: "transaksi kemarin apa saja?", want: true},
		{text: "cek saldo", want: true},
		{text: "invoice mana yang belum dibayar?", want: true},
		{text: "estimasi cash flow bulan depan", want: true},
		{text: "mengapa pengeluaran bulan ini meningkat?", want: true},
		{text: "pengeluaran mana yang tidak sesuai anggaran?", want: true},
		{text: "apakah pengeluaran buat makan melebihi anggaran?", want: true},
		{text: "transaksi paling besar bulan ini", want: true},
		{text: "apakah ada pengeluaran tidak biasa bulan ini", want: true},
		{text: "cari transaksi kopi", want: true},
		{text: "berapa burn rate dan saldo akhir siklus ini", want: true},
		{text: "apakah saldo cukup sampai gajian", want: true},
		{text: "cek kesehatan keuangan saya", want: true},
		{text: "berapa runway dana darurat saya", want: true},
		{text: "cek rasio utang terhadap pemasukan", want: true},
		{text: "ada peringatan atau alert hari ini", want: true},
		{text: "pengeluaran siklus lalu", want: true},

		// Negative cases: must stay on specialized or write handlers
		{text: "apa itu dana darurat?", want: false},
		{text: "catat makan siang 25rb", want: false},
		{text: "beli kopi 18rb", want: false},
		{text: "terima gaji 5jt", want: false},
		{text: "makan kemarin 30rb", want: false},
		{text: "hapus transaksi fossil 8jt", want: false},
		{text: "ubah budget jadi 2jt", want: false},
		{text: "bayar tagihan listrik 300rb", want: false},
		{text: "apakah makan 80rb sehari boros?", want: false},
		{text: "kalau beli hp 5jt bulan depan gimana?", want: false},
		{text: "cek mutasi bank", want: false},
		{text: "beri saya saran pengeluaran untuk 7 hari ke depan", want: false},
	}

	for _, tc := range tests {
		if got := isReadToolDataQuestion(tc.text); got != tc.want {
			t.Errorf("isReadToolDataQuestion(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func msgPtr(s string) *string { return &s }

func TestRequestTextMergesClarificationAnswers(t *testing.T) {
	cases := []struct {
		name    string
		history []plainHistoryMessage
		current string
		want    string
	}{
		{
			name: "single clarification question merges",
			history: []plainHistoryMessage{
				{Role: "user", Text: "pengeluaran makan berapa?"},
				{Role: "assistant", Text: "Untuk periode kapan?"},
			},
			current: "kemarin",
			want:    "pengeluaran makan berapa?\nkemarin",
		},
		{
			name: "two clarifying questions merge up to cap of 3 parts",
			history: []plainHistoryMessage{
				{Role: "user", Text: "cek pengeluaran"},
				{Role: "assistant", Text: "Untuk periode kapan?"},
				{Role: "user", Text: "bulan ini"},
				{Role: "assistant", Text: "Kategori apa?"},
			},
			current: "makan",
			want:    "cek pengeluaran\nbulan ini\nmakan",
		},
		{
			name: "assistant statement without question mark stops merge",
			history: []plainHistoryMessage{
				{Role: "user", Text: "pengeluaran makan bulan ini?"},
				{Role: "assistant", Text: "Pengeluaran kategori Makan pada Desember 2026: Rp500.000 (4 transaksi)."},
			},
			current: "kalau bulan lalu?",
			want:    "kalau bulan lalu?",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := requestText(tc.history, tc.current); got != tc.want {
				t.Errorf("requestText() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStep3FollowUpPreservesCategoryFromPersistedToolHistory(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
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

	turn1Caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "get_expense_summary", map[string]any{
					"from":     "2026-12-01",
					"to":       "2026-12-31",
					"category": "Makan",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Ini ringkasan pengeluaran kategori Makan.",
				})
			},
		},
	}

	tctx1 := newToolTurnContext(uuid.New(), now, loc, "pengeluaran makan bulan ini?", defaultTestCategories())
	out1, err := runReadToolLoop(context.Background(), turn1Caller, store, tctx1, nil)
	if err != nil {
		t.Fatalf("turn 1 runReadToolLoop() error = %v", err)
	}
	if len(out1.Messages) == 0 {
		t.Fatal("expected turn 1 Messages to be populated for persistence")
	}

	encodedTrace, err := encodePersistedToolTurn(out1.Trace, out1.Messages)
	if err != nil {
		t.Fatalf("encodePersistedToolTurn() error = %v", err)
	}

	rows := []generated.AssistantMessage{
		{Role: "user", Content: msgPtr("pengeluaran makan bulan ini?")},
		{Role: "assistant", Content: msgPtr(out1.Reply), ToolCalls: encodedTrace},
	}

	plainHist, toolHist, lastUsedRead := extractConversationContext(rows, "kalau bulan lalu?")
	if !lastUsedRead {
		t.Fatal("lastTurnUsedReadTool = false, want true")
	}
	if !validToolMessageSequence(toolHist) {
		t.Fatalf("extracted toolHistory has invalid OpenAI sequence: %+v", toolHist)
	}
	merged := requestText(plainHist, "kalau bulan lalu?")
	useLoop, isFollowUp := shouldRouteToReadToolLoop("kalau bulan lalu?", merged, lastUsedRead, now, loc, defaultTestCategories())
	if !useLoop || !isFollowUp {
		t.Fatalf("shouldRouteToReadToolLoop = (%v, %v), want (true, true)", useLoop, isFollowUp)
	}

	turn2Caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				foundCatCall := false
				for _, m := range req.Messages {
					for _, tc := range m.ToolCalls {
						if tc.Function.Name == "get_expense_summary" && strings.Contains(tc.Function.Arguments, `"category":"Makan"`) {
							foundCatCall = true
						}
					}
				}
				if !foundCatCall {
					rawReq, _ := json.Marshal(req.Messages)
					t.Fatalf("turn 2 request missing turn 1 tool_call category Makan: %s", string(rawReq))
				}
				return toolCallResponse("tc_2_1", "get_expense_summary", map[string]any{
					"from":     "2026-11-01",
					"to":       "2026-11-30",
					"category": "Makan",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2_2", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Berikut perbandingan bulan lalu untuk kategori yang sama.",
				})
			},
		},
	}

	tctx2 := newToolTurnContext(uuid.New(), now, loc, merged, defaultTestCategories())
	tctx2.CurrentText = "kalau bulan lalu?"
	tctx2.FollowUp = isFollowUp
	out2, err := runReadToolLoop(context.Background(), turn2Caller, store, tctx2, toolHist)
	if err != nil {
		t.Fatalf("turn 2 runReadToolLoop() error = %v", err)
	}
	if store.capturedCat != "Makan" || store.capturedSpan.From != "2026-11-01" || store.capturedSpan.To != "2026-11-30" {
		t.Errorf("turn 2 store query = cat:%q span:%+v, want Makan 2026-11-01..2026-11-30", store.capturedCat, store.capturedSpan)
	}
	for _, want := range []string{"Makan", "November 2026", "Rp350.000"} {
		if !strings.Contains(out2.Reply, want) {
			t.Errorf("turn 2 reply missing %q: %s", want, out2.Reply)
		}
	}
}

func TestStep3ClarificationReplyKemarinResolvesSingleDay(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		summaryFn: func(r period.Range, _ period.DateRange, _ *CategoryDTO) toolExpenseSummary {
			return toolExpenseSummary{
				Period:  periodDTO(r),
				Summary: SummaryDTO{Expense: 65000, Net: -65000},
			}
		},
	}

	turn1Caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_ask", "finish", map[string]any{
					"resultIds": []string{},
					"note":      "",
					"askUser":   "Untuk periode kapan?",
				})
			},
		},
	}

	tctx1 := newToolTurnContext(uuid.New(), now, loc, "pengeluaran berapa?", defaultTestCategories())
	out1, err := runReadToolLoop(context.Background(), turn1Caller, store, tctx1, nil)
	if err != nil {
		t.Fatalf("turn 1 error = %v", err)
	}
	if out1.Reply != "Untuk periode kapan?" {
		t.Fatalf("turn 1 reply = %q, want Untuk periode kapan?", out1.Reply)
	}
	encoded1, err := encodePersistedToolTurn(out1.Trace, out1.Messages)
	if err != nil {
		t.Fatalf("encodePersistedToolTurn() error = %v", err)
	}

	rows := []generated.AssistantMessage{
		{Role: "user", Content: msgPtr("pengeluaran berapa?")},
		{Role: "assistant", Content: msgPtr(out1.Reply), ToolCalls: encoded1},
	}
	plainHist, toolHist, lastUsedRead := extractConversationContext(rows, "kemarin")
	merged := requestText(plainHist, "kemarin")
	if merged != "pengeluaran berapa?\nkemarin" {
		t.Fatalf("merged requestText = %q, want pengeluaran berapa?\\nkemarin", merged)
	}
	useLoop, isFollowUp := shouldRouteToReadToolLoop("kemarin", merged, lastUsedRead, now, loc, defaultTestCategories())
	if !useLoop || !isFollowUp {
		t.Fatalf("shouldRouteToReadToolLoop = (%v, %v), want (true, true)", useLoop, isFollowUp)
	}

	turn2Caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_wrong", "get_expense_summary", map[string]any{
					"from": "2026-12-04",
					"to":   "2026-12-10",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, "2026-12-09 s/d 2026-12-09") {
					t.Fatalf("expected yesterday rejection, got %s", last.Content)
				}
				return toolCallResponse("tc_right", "get_expense_summary", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_done", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Berikut pengeluaran kemarin.",
				})
			},
		},
	}

	tctx2 := newToolTurnContext(uuid.New(), now, loc, merged, defaultTestCategories())
	tctx2.CurrentText = "kemarin"
	tctx2.FollowUp = isFollowUp
	out2, err := runReadToolLoop(context.Background(), turn2Caller, store, tctx2, toolHist)
	if err != nil {
		t.Fatalf("turn 2 error = %v", err)
	}
	if !strings.Contains(out2.Reply, "9 Desember 2026") || !strings.Contains(out2.Reply, "Rp65.000") {
		t.Errorf("turn 2 reply = %q, want 9 Desember 2026 and Rp65.000", out2.Reply)
	}
}

func TestStep3AmbiguousQuestionAnsweredWithConcreteDateDoesNotDeadlock(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		summaryFn: func(r period.Range, _ period.DateRange, _ *CategoryDTO) toolExpenseSummary {
			return toolExpenseSummary{
				Period:  periodDTO(r),
				Summary: SummaryDTO{Expense: 30000, Net: -30000},
			}
		},
	}

	rows := []generated.AssistantMessage{
		{Role: "user", Content: msgPtr("pengeluaran jumat depan berapa?")},
		{Role: "assistant", Content: msgPtr("Tanggal pastinya berapa?"), ToolCalls: []byte(`{"trace":["tool_loop","tool:finish"]}`)},
	}
	plainHist, toolHist, lastUsedRead := extractConversationContext(rows, "kemarin")
	merged := requestText(plainHist, "kemarin")

	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "get_expense_summary", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Ini ringkasannya.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, merged, defaultTestCategories())
	tctx.CurrentText = "kemarin"
	tctx.FollowUp = lastUsedRead
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, toolHist)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if !strings.Contains(out.Reply, "9 Desember 2026") || !strings.Contains(out.Reply, "Rp30.000") {
		t.Errorf("reply = %q, want 9 Desember 2026 and Rp30.000", out.Reply)
	}
}

func TestPersistAndCompactToolHistoryWindowAndTruncation(t *testing.T) {
	items := make([]map[string]any, 0, 30)
	for i := 1; i <= 30; i++ {
		items = append(items, map[string]any{
			"id":          "tx-" + string(rune('a'+(i%26))),
			"description": "Item Transaksi",
			"amount":      10000 * i,
		})
	}
	largeToolJSON := mustJSON(map[string]any{
		"ok":       true,
		"resultId": "res_1",
		"period":   "Desember 2026",
		"count":    30,
		"items":    items,
	})
	msgs := []ai.ToolMessage{
		{
			Role: "assistant",
			ToolCalls: []ai.ToolCall{
				{
					ID:           "call_1",
					Type:         "function",
					ExtraContent: json.RawMessage(`{"google":{"thought_signature":"sig-persisted"}}`),
					Function:     ai.ToolCallFunction{Name: "list_transactions", Arguments: `{"from":"2026-12-01","to":"2026-12-31"}`},
				},
			},
		},
		{Role: "tool", ToolCallID: "call_1", Content: largeToolJSON},
		{
			Role: "assistant",
			ToolCalls: []ai.ToolCall{
				{ID: "call_2", Type: "function", Function: ai.ToolCallFunction{Name: "finish", Arguments: `{"resultIds":["res_1"],"note":"Ini hasilnya."}`}},
			},
		},
		{Role: "tool", ToolCallID: "call_2", Content: `{"ok":true}`},
	}

	compacted := compactToolMessagesForHistory(msgs)
	if len(compacted) == 0 || len(compacted[0].ToolCalls) == 0 || !strings.Contains(string(compacted[0].ToolCalls[0].ExtraContent), "sig-persisted") {
		t.Fatalf("compacted ExtraContent lost: %+v", compacted)
	}
	origSig := string(msgs[0].ToolCalls[0].ExtraContent)
	msgs[0].ToolCalls[0].ExtraContent[0] = 'X'
	if string(compacted[0].ToolCalls[0].ExtraContent) != origSig {
		t.Fatalf("compacted ExtraContent aliased caller slice: got %q, want %q", string(compacted[0].ToolCalls[0].ExtraContent), origSig)
	}
	msgs[0].ToolCalls[0].ExtraContent = json.RawMessage(origSig)
	var toolPayload map[string]any
	if err := json.Unmarshal([]byte(compacted[1].Content), &toolPayload); err != nil {
		t.Fatalf("unmarshal compacted tool payload: %v", err)
	}
	if int(toolPayload["count"].(float64)) != 30 || toolPayload["resultId"] != "res_1" {
		t.Errorf("compacted metadata lost: %#v", toolPayload)
	}
	compactedItems, _ := toolPayload["items"].([]any)
	if len(compactedItems) > maxPersistedToolTxItems {
		t.Errorf("compacted items = %d, want <= %d", len(compactedItems), maxPersistedToolTxItems)
	}

	encodedTurn, err := encodePersistedToolTurn([]string{"tool_loop", "tool:finish"}, msgs)
	if err != nil {
		t.Fatalf("encodePersistedToolTurn() error = %v", err)
	}

	// Build 3 turns (> maxToolHistoryMessages = 10 total messages) and verify
	// windowing drops oldest whole turns without breaking tool_call adjacency.
	rows := []generated.AssistantMessage{
		{Role: "user", Content: msgPtr("turn 1")},
		{Role: "assistant", Content: msgPtr("reply 1"), ToolCalls: encodedTurn},
		{Role: "user", Content: msgPtr("turn 2")},
		{Role: "assistant", Content: msgPtr("reply 2"), ToolCalls: encodedTurn},
		{Role: "user", Content: msgPtr("turn 3")},
		{Role: "assistant", Content: msgPtr("reply 3"), ToolCalls: encodedTurn},
	}
	_, toolHist, lastUsedRead := extractConversationContext(rows, "turn 4")
	if !lastUsedRead {
		t.Fatal("lastUsedRead = false, want true")
	}
	if len(toolHist) > maxToolHistoryMessages {
		t.Errorf("len(toolHist) = %d, want <= %d", len(toolHist), maxToolHistoryMessages)
	}
	if !validToolMessageSequence(toolHist) {
		t.Fatalf("windowed toolHist broke OpenAI tool sequence: %+v", toolHist)
	}
	foundPersistedSig := false
	for _, msg := range toolHist {
		for _, tc := range msg.ToolCalls {
			if tc.ID == "call_1" && strings.Contains(string(tc.ExtraContent), "sig-persisted") {
				foundPersistedSig = true
			}
		}
	}
	if !foundPersistedSig {
		t.Errorf("extracted toolHist lost call_1 ExtraContent: %+v", toolHist)
	}

	// Legacy trace arrays remain backward compatible.
	legacy := decodePersistedToolTurn([]byte(`["intent","ai"]`))
	if len(legacy.Trace) != 2 || legacy.Trace[0] != "intent" || len(legacy.Messages) != 0 {
		t.Errorf("decode legacy array = %+v, want 2 trace items and empty messages", legacy)
	}
}

func TestFollowUpDoesNotHijackExplicitCommands(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	cats := defaultTestCategories()

	for _, cmd := range []string{
		"ganti oli motor ke bengkel 150rb",
		"ubah budget jadi 2jt",
		"kalau beli hp 5jt bulan depan gimana?",
		"apakah makan 80rb sehari boros?",
		"cek mutasi bank",
		"cek saldo",
		"invoice belum dibayar",
		"estimasi cash flow bulan depan",
		"mengapa pengeluaran bulan ini meningkat?",
	} {
		useLoop, isFollowUp, _ := shouldRouteToToolLoop(cmd, cmd, true, now, loc, cats)
		if !useLoop || isFollowUp {
			t.Errorf("shouldRouteToToolLoop(%q, lastTurnUsedReadTool=true) = (%v, %v), want (true, false)", cmd, useLoop, isFollowUp)
		}
	}

	if useLoop, _, _ := shouldRouteToToolLoop("beri saya saran pengeluaran untuk 7 hari ke depan", "beri saya saran pengeluaran untuk 7 hari ke depan", true, now, loc, cats); useLoop {
		t.Error("expected upcoming spending advice to stay on dedicated handler (useLoop=false)")
	}
}

func multiToolCallResponse(calls ...ai.ToolCall) ai.ToolChatResponse {
	return ai.ToolChatResponse{
		Message: ai.ToolMessage{
			Role:      "assistant",
			ToolCalls: calls,
		},
		ToolCalls: calls,
	}
}

func makeToolCall(id, name string, args any) ai.ToolCall {
	raw, _ := json.Marshal(args)
	return ai.ToolCall{
		ID:   id,
		Type: "function",
		Function: ai.ToolCallFunction{
			Name:      name,
			Arguments: string(raw),
		},
	}
}

func TestAskedNegationRules(t *testing.T) {
	tests := []struct {
		text string
		verb string
		want bool
	}{
		{text: "hapus transaksi kemarin", verb: "delete", want: true},
		{text: "jangan hapus transaksi kemarin", verb: "delete", want: false},
		{text: "tidak jadi hapus kopi", verb: "delete", want: false},
		{text: "batal hapus transaksi X", verb: "delete", want: false},
		{text: "batalkan transaksi kopi", verb: "delete", want: true},
		{text: "jangan batalkan transaksi kopi", verb: "delete", want: false},
		{text: "bukan hapus, cuma mau lihat", verb: "delete", want: false},
		{text: "jangan dihapus dulu", verb: "delete", want: false},
		{text: "ubah harga fossil 8jt jadi 6jt", verb: "update", want: true},
		{text: "jangan ubah harga fossil", verb: "update", want: false},
	}

	for _, tc := range tests {
		re := deleteVerbRe
		if tc.verb == "update" {
			re = updateVerbRe
		}
		if got := asked(tc.text, re); got != tc.want {
			t.Errorf("asked(%q, %s) = %v, want %v", tc.text, tc.verb, got, tc.want)
		}
	}
}

func TestStep5JanganHapusDeletesNothing(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		txFn: func(_ *period.Range, _ *period.DateRange, _ *CategoryDTO, _ string, _ int) []TransactionDTO {
			return []TransactionDTO{
				{ID: "tx-fossil", Description: "Jam tangan fossil", Type: "expense", Amount: 8000000, OccurredAt: "2026-12-01T10:00:00+07:00"},
			}
		},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "list_transactions", map[string]any{
					"query": "fossil",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "delete_transaction", map[string]any{
					"id": "tx-fossil",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, `"done":false`) {
					t.Fatalf("expected delete refusal tool output, got %s", last.Content)
				}
				return toolCallResponse("tc_3", "finish", map[string]any{
					"resultIds": []string{},
					"note":      "Baik, transaksi tidak jadi dihapus.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "jangan hapus transaksi X", defaultTestCategories())
	tctx.WriteIntent = true
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if store.deleteCount != 0 {
		t.Errorf("deleteCount = %d, want 0", store.deleteCount)
	}
	if out.Reply != "Baik, transaksi tidak jadi dihapus." {
		t.Errorf("reply = %q, want refusal note", out.Reply)
	}
}

func TestStep5DuplicateDeleteExecutesOnlyOnce(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		txFn: func(_ *period.Range, _ *period.DateRange, _ *CategoryDTO, _ string, _ int) []TransactionDTO {
			return []TransactionDTO{
				{ID: "tx-kopi", Description: "Kopi Susu", Type: "expense", Amount: 25000, OccurredAt: "2026-12-09T09:00:00+07:00", Version: 1},
			}
		},
		deleteFn: func(targetID, _ string, _ string) (TransactionDTO, error) {
			return TransactionDTO{ID: targetID, Description: "Kopi Susu", Type: "expense", Amount: 25000, OccurredAt: "2026-12-09T09:00:00+07:00"}, nil
		},
	}

	// Verify in-turn duplicate tool call deduplication AND same-message replay deduplication.
	caller1 := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "list_transactions", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return multiToolCallResponse(
					makeToolCall("tc_del_1", "delete_transaction", map[string]any{"id": "tx-kopi"}),
					makeToolCall("tc_del_2", "delete_transaction", map[string]any{"id": "tx-kopi"}),
				)
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, `"skipped":true`) {
					t.Fatalf("second delete should be skipped=true, got %s", last.Content)
				}
				return toolCallResponse("tc_3", "finish", map[string]any{
					"resultIds": []string{"res_2"},
					"note":      "Transaksi sudah dibatalkan.",
				})
			},
		},
	}

	tctx1 := newToolTurnContext(uuid.New(), now, loc, "hapus transaksi kopi kemarin", defaultTestCategories())
	tctx1.MessageID = "msg-123"
	tctx1.WriteIntent = true
	out1, err := runReadToolLoop(context.Background(), caller1, store, tctx1, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if store.deleteCount != 1 {
		t.Fatalf("deleteCount after duplicate in-turn calls = %d, want 1", store.deleteCount)
	}
	if store.lastRequestID != "msg-123:delete:tx-kopi" {
		t.Errorf("requestID = %q, want msg-123:delete:tx-kopi", store.lastRequestID)
	}
	if !strings.Contains(out1.Reply, "Kopi Susu") || !strings.Contains(out1.Reply, "Rp25.000") {
		t.Errorf("reply = %q, want Kopi Susu and Rp25.000", out1.Reply)
	}

	// Simulate an exact messageId retry against the store: DB-layer idempotency skips again.
	caller2 := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "list_transactions", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "delete_transaction", map[string]any{"id": "tx-kopi"})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_3", "finish", map[string]any{
					"resultIds": []string{"res_2"},
					"note":      "Transaksi sudah dibatalkan.",
				})
			},
		},
	}
	tctx2 := newToolTurnContext(uuid.New(), now, loc, "hapus transaksi kopi kemarin", defaultTestCategories())
	tctx2.MessageID = "msg-123"
	tctx2.WriteIntent = true
	if _, err := runReadToolLoop(context.Background(), caller2, store, tctx2, nil); err != nil {
		t.Fatalf("replay runReadToolLoop() error = %v", err)
	}
	if store.deleteCount != 1 {
		t.Errorf("deleteCount after same-messageId retry = %d, want 1", store.deleteCount)
	}
}

func TestStep5DeleteRejectsUnobservedID(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		txFn: func(_ *period.Range, _ *period.DateRange, _ *CategoryDTO, _ string, _ int) []TransactionDTO {
			return []TransactionDTO{
				{ID: "tx-kopi", Description: "Kopi Susu", Type: "expense", Amount: 25000, OccurredAt: "2026-12-09T09:00:00+07:00"},
			}
		},
		deleteFn: func(targetID, _ string, _ string) (TransactionDTO, error) {
			return TransactionDTO{ID: targetID, Description: "Kopi Susu", Type: "expense", Amount: 25000, OccurredAt: "2026-12-09T09:00:00+07:00"}, nil
		},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "delete_transaction", map[string]any{
					"id": "tx-fabricated",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, `"done":false`) || !strings.Contains(last.Content, "list_transactions") {
					t.Fatalf("expected unobserved ID rejection, got %s", last.Content)
				}
				if store.deleteCount != 0 {
					t.Fatalf("delete executed before list_transactions!")
				}
				return toolCallResponse("tc_2", "list_transactions", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_3", "delete_transaction", map[string]any{
					"id": "tx-kopi",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_4", "finish", map[string]any{
					"resultIds": []string{"res_2"},
					"note":      "Transaksi sudah dihapus.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "hapus transaksi kopi kemarin", defaultTestCategories())
	tctx.WriteIntent = true
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if store.deleteCount != 1 {
		t.Errorf("deleteCount = %d, want 1", store.deleteCount)
	}
	if !strings.Contains(out.Reply, "Kopi Susu") || !strings.Contains(out.Reply, "Rp25.000") {
		t.Errorf("reply = %q, want Kopi Susu Rp25.000", out.Reply)
	}
}

func TestStep5UpdateTransactionFossil8JtTo6Jt(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		txFn: func(_ *period.Range, _ *period.DateRange, _ *CategoryDTO, query string, _ int) []TransactionDTO {
			return []TransactionDTO{
				{ID: "tx-fossil", Description: "Jam tangan fossil", Type: "expense", Amount: 8000000, OccurredAt: "2026-12-01T10:00:00+07:00", Version: 2},
			}
		},
		updateFn: func(targetID string, in UpdateTransactionInput, _ string) (TransactionDTO, error) {
			return TransactionDTO{
				ID:          targetID,
				Description: "Jam tangan fossil",
				Type:        "expense",
				Amount:      *in.Amount,
				OccurredAt:  "2026-12-01T10:00:00+07:00",
				Version:     in.Version + 1,
			}, nil
		},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "list_transactions", map[string]any{
					"query": "fossil",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "update_transaction", map[string]any{
					"id":     "tx-fossil",
					"amount": 6000000,
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_3", "finish", map[string]any{
					"resultIds": []string{"res_2"},
					"note":      "Harga transaksi sudah diperbarui.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, "jam tangan fossil 8 jt ganti harga menjadi 6 jt karna saya salah ingat", defaultTestCategories())
	tctx.MessageID = "msg-456"
	tctx.WriteIntent = true
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if store.capturedQuery != "fossil" {
		t.Errorf("capturedQuery = %q, want fossil", store.capturedQuery)
	}
	if store.updateCount != 1 {
		t.Fatalf("updateCount = %d, want 1", store.updateCount)
	}
	if store.lastUpdateIn.Version != 2 || store.lastUpdateIn.Amount == nil || *store.lastUpdateIn.Amount != 6000000 {
		t.Errorf("update input = %+v, want version=2 amount=6000000", store.lastUpdateIn)
	}
	if store.lastRequestID != "msg-456:update:tx-fossil" {
		t.Errorf("requestID = %q, want msg-456:update:tx-fossil", store.lastRequestID)
	}
	if out.Card.Type != "transaction_result" {
		t.Errorf("card type = %q, want transaction_result", out.Card.Type)
	}
	for _, want := range []string{"Jam tangan fossil", "Rp8.000.000", "Rp6.000.000"} {
		if !strings.Contains(out.Reply, want) {
			t.Errorf("reply missing %q: %s", want, out.Reply)
		}
	}
}

func TestStep5MultiTurnNegationBlocksDelete(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := &fakeReadToolStore{
		categories: defaultTestCategories(),
		txFn: func(_ *period.Range, _ *period.DateRange, _ *CategoryDTO, _ string, _ int) []TransactionDTO {
			return []TransactionDTO{
				{ID: "tx-kopi", Description: "Kopi Susu", Type: "expense", Amount: 25000, OccurredAt: "2026-12-09T09:00:00+07:00"},
			}
		},
	}

	rows := []generated.AssistantMessage{
		{Role: "user", Content: msgPtr("hapus transaksi kopi")},
		{Role: "assistant", Content: msgPtr("Transaksi kopi yang mana?"), ToolCalls: []byte(`{"trace":["tool_loop","tool:finish"]}`)},
	}
	plainHist, toolHist, lastUsedRead := extractConversationContext(rows, "jangan hapus")
	merged := requestText(plainHist, "jangan hapus")
	useLoop, isFollowUp, isWrite := shouldRouteToToolLoop("jangan hapus", merged, lastUsedRead, now, loc, defaultTestCategories())
	if !useLoop || !isWrite {
		t.Fatalf("shouldRouteToToolLoop = (%v, %v, %v), want useLoop=true isWrite=true", useLoop, isFollowUp, isWrite)
	}

	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "list_transactions", map[string]any{"query": "kopi"})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "delete_transaction", map[string]any{"id": "tx-kopi"})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, `"done":false`) {
					t.Fatalf("expected multi-turn negation block, got %s", last.Content)
				}
				return toolCallResponse("tc_3", "finish", map[string]any{
					"resultIds": []string{},
					"note":      "Baik, penghapusan dibatalkan.",
				})
			},
		},
	}

	tctx := newToolTurnContext(uuid.New(), now, loc, merged, defaultTestCategories())
	tctx.CurrentText = "jangan hapus"
	tctx.FollowUp = isFollowUp
	tctx.WriteIntent = isWrite
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, toolHist)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if store.deleteCount != 0 {
		t.Errorf("deleteCount = %d, want 0", store.deleteCount)
	}
	if out.Reply != "Baik, penghapusan dibatalkan." {
		t.Errorf("reply = %q, want refusal note", out.Reply)
	}
}

func TestStep5WriteRoutingBoundary(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{text: "hapus transaksi kopi", want: true},
		{text: "jangan hapus transaksi X", want: true},
		{text: "ubah kopi jadi 15rb", want: true},
		{text: "jam tangan fossil 8 jt ganti harga menjadi 6 jt", want: true},
		{text: "hapus transaksi fossil 8 jt dan rubah menjadi 6 juta", want: true},
		{text: "batalkan transaksi kopi", want: true},
		{text: "ganti oli motor ke bengkel 150rb", want: false},
		{text: "ubah budget jadi 2jt", want: false},
		{text: "catat makan siang 25rb", want: false},
		{text: "cek saldo", want: false},
		{text: "invoice mana yang belum dibayar?", want: false},
	}

	for _, tc := range tests {
		if got := isWriteToolRequest(tc.text); got != tc.want {
			t.Errorf("isWriteToolRequest(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

type statefulToolStore struct {
	categories     []CategoryDTO
	accounts       []AccountDTO
	rows           []TransactionDTO
	executedWrites map[string]TransactionDTO
	lastSpan       period.DateRange
}

func newStatefulToolStore() *statefulToolStore {
	return &statefulToolStore{
		categories: defaultTestCategories(),
		accounts: []AccountDTO{
			{ID: "acc-cash", Name: "Cash", Type: "cash"},
			{ID: "acc-bca", Name: "BCA", Type: "bank"},
		},
		executedWrites: make(map[string]TransactionDTO),
	}
}

func (s *statefulToolStore) ListCategories(_ context.Context) ([]CategoryDTO, error) {
	return s.categories, nil
}

func (s *statefulToolStore) ListAccounts(_ context.Context) ([]AccountDTO, error) {
	return s.accounts, nil
}

func (s *statefulToolStore) CreateTransaction(_ context.Context, in CreateTransactionInput, requestID string) (TransactionDTO, []Warning, bool, error) {
	if prev, ok := s.executedWrites[requestID]; ok {
		return prev, nil, true, nil
	}
	var catName *string
	if in.CategoryID != nil {
		for _, c := range s.categories {
			if c.ID == *in.CategoryID {
				n := c.Name
				catName = &n
				break
			}
		}
	}
	occ := time.Now().UTC()
	if in.OccurredAt != nil {
		occ = in.OccurredAt.UTC()
	}
	tx := TransactionDTO{
		ID:           fmt.Sprintf("tx-state-%d", len(s.rows)+1),
		Type:         in.Type,
		Amount:       in.Amount,
		Currency:     "IDR",
		Description:  in.Description,
		CategoryID:   in.CategoryID,
		CategoryName: catName,
		OccurredAt:   occ.Format(time.RFC3339),
		Source:       in.Source,
		Status:       "active",
		Version:      1,
	}
	s.rows = append(s.rows, tx)
	s.executedWrites[requestID] = tx
	return tx, nil, false, nil
}

func (s *statefulToolStore) ExpenseSummary(_ context.Context, r period.Range, dr period.DateRange, category *CategoryDTO) (toolExpenseSummary, error) {
	s.lastSpan = dr
	var (
		sum       SummaryDTO
		catTotals = make(map[string]*CategorySpendDTO)
	)
	for _, row := range s.rows {
		if row.Status != "active" {
			continue
		}
		ts, err := time.Parse(time.RFC3339, row.OccurredAt)
		if err != nil || ts.Before(r.Start) || !ts.Before(r.End) {
			continue
		}
		switch row.Type {
		case "income":
			sum.Income += row.Amount
		case "expense":
			sum.Expense += row.Amount
			catID := ""
			catName := "Tanpa kategori"
			if row.CategoryID != nil {
				catID = *row.CategoryID
			}
			if row.CategoryName != nil && *row.CategoryName != "" {
				catName = *row.CategoryName
			}
			entry := catTotals[catName]
			if entry == nil {
				var idPtr *string
				if catID != "" {
					idCopy := catID
					idPtr = &idCopy
				}
				entry = &CategorySpendDTO{CategoryID: idPtr, Name: catName}
				catTotals[catName] = entry
			}
			entry.Total += row.Amount
			entry.TransactionCount++
		}
	}
	sum.Net = sum.Income - sum.Expense

	if category != nil {
		out := toolExpenseSummary{
			Period:           periodDTO(r),
			FilteredCategory: category.Name,
		}
		if matched := catTotals[category.Name]; matched != nil {
			matched.Percent = 1.0
			out.FilteredTotal = matched.Total
			out.FilteredCount = matched.TransactionCount
			out.Summary = SummaryDTO{Expense: matched.Total, Net: -matched.Total}
			out.Categories = []CategorySpendDTO{*matched}
		}
		return out, nil
	}

	cats := make([]CategorySpendDTO, 0, len(catTotals))
	for _, entry := range catTotals {
		if sum.Expense > 0 {
			entry.Percent = float64(entry.Total) / float64(sum.Expense)
		}
		cats = append(cats, *entry)
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i].Total > cats[j].Total })
	return toolExpenseSummary{
		Period:     periodDTO(r),
		Summary:    sum,
		Categories: cats,
	}, nil
}

func (s *statefulToolStore) ListTransactions(_ context.Context, r *period.Range, dr *period.DateRange, category *CategoryDTO, query string, limit int) ([]TransactionDTO, error) {
	if dr != nil {
		s.lastSpan = *dr
	}
	qLower := strings.ToLower(strings.TrimSpace(query))
	out := make([]TransactionDTO, 0, len(s.rows))
	for i := len(s.rows) - 1; i >= 0; i-- {
		row := s.rows[i]
		if row.Status != "active" {
			continue
		}
		if r != nil {
			ts, err := time.Parse(time.RFC3339, row.OccurredAt)
			if err != nil || ts.Before(r.Start) || !ts.Before(r.End) {
				continue
			}
		}
		if category != nil && (row.CategoryID == nil || *row.CategoryID != category.ID) {
			continue
		}
		if qLower != "" && !strings.Contains(strings.ToLower(row.Description), qLower) {
			continue
		}
		out = append(out, row)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *statefulToolStore) BudgetStatus(_ context.Context, periodRaw string) (toolBudgetStatusData, error) {
	return toolBudgetStatusData{PeriodLabel: periodRaw}, nil
}

func (s *statefulToolStore) ListUnpaidInvoices(_ context.Context, _ string) ([]InvoiceDTO, error) {
	return nil, nil
}

func (s *statefulToolStore) CashFlowForecast(_ context.Context) (CashFlowForecastDTO, error) {
	return CashFlowForecastDTO{}, nil
}

func (s *statefulToolStore) CompareSpending(_ context.Context, _ string) (toolSpendingComparison, error) {
	return toolSpendingComparison{}, nil
}

func (s *statefulToolStore) LargestTransactions(_ context.Context, _ string, _ string, _ *CategoryDTO, _ int) (LargestTransactionsDTO, error) {
	return LargestTransactionsDTO{}, nil
}

func (s *statefulToolStore) UnusualSpending(_ context.Context, _ string, _ *CategoryDTO) (UnusualSpendingDTO, error) {
	return UnusualSpendingDTO{}, nil
}

func (s *statefulToolStore) BurnRate(_ context.Context) (BurnRateDTO, error) {
	return BurnRateDTO{}, nil
}

func (s *statefulToolStore) FinancialHealth(_ context.Context) (FinancialHealthDTO, error) {
	return FinancialHealthDTO{}, nil
}

func (s *statefulToolStore) Alerts(_ context.Context) (AlertsSummaryDTO, error) {
	return AlertsSummaryDTO{}, nil
}

func (s *statefulToolStore) DeleteTransaction(_ context.Context, _, _, _ string) (TransactionDTO, bool, error) {
	return TransactionDTO{}, false, Invalid("unsupported", "not used in test")
}

func (s *statefulToolStore) UpdateTransaction(_ context.Context, _ string, _ UpdateTransactionInput, _ string) (TransactionDTO, bool, error) {
	return TransactionDTO{}, false, Invalid("unsupported", "not used in test")
}

func (s *statefulToolStore) CreateBudgetProposal(_ context.Context, _ CreateProposalInput, _ string) (BudgetProposalDTO, bool, error) {
	return BudgetProposalDTO{}, false, Invalid("unsupported", "not used in test")
}

func TestToolLoopCreateThenExpenseSummaryEndToEnd(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	store := newStatefulToolStore()

	// Turn 1: record today's expense "catat makan siang 25rb"
	caller1 := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "create_transaction", map[string]any{
					"type":        "expense",
					"amount":      25000,
					"description": "Makan siang",
					"category":    "Makan",
					"account":     "Cash",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Transaksi sudah saya catat.",
				})
			},
		},
	}
	tctx1 := newToolTurnContext(uuid.New(), now, loc, "catat makan siang 25rb", defaultTestCategories())
	tctx1.MessageID = "e2e-1"
	tctx1.WriteIntent = true
	out1, err := runReadToolLoop(context.Background(), caller1, store, tctx1, nil)
	if err != nil {
		t.Fatalf("turn 1 error = %v", err)
	}
	if out1.Card.Type != "transaction_result" || !strings.Contains(out1.Reply, "Makan siang") || !strings.Contains(out1.Reply, "Rp25.000") {
		t.Fatalf("turn 1 unexpected outcome: card=%+v reply=%q", out1.Card, out1.Reply)
	}

	// Turn 2: record yesterday's coffee "catat beli kopi kemarin 18rb", verifying wrong-date rejection + retry
	caller2 := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2_1", "create_transaction", map[string]any{
					"type":        "expense",
					"amount":      18000,
					"description": "Beli kopi",
					"category":    "Makan",
					"date":        "2026-12-10",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, `"done":false`) || !strings.Contains(last.Content, "2026-12-09") {
					t.Fatalf("expected yesterday date rejection, got %s", last.Content)
				}
				return toolCallResponse("tc_2_2", "create_transaction", map[string]any{
					"type":        "expense",
					"amount":      18000,
					"description": "Beli kopi",
					"category":    "Makan",
					"date":        "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_2_3", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Transaksi kemarin berhasil dicatat.",
				})
			},
		},
	}
	tctx2 := newToolTurnContext(uuid.New(), now, loc, "catat beli kopi kemarin 18rb", defaultTestCategories())
	tctx2.MessageID = "e2e-2"
	tctx2.WriteIntent = true
	out2, err := runReadToolLoop(context.Background(), caller2, store, tctx2, nil)
	if err != nil {
		t.Fatalf("turn 2 error = %v", err)
	}
	if len(store.rows) != 2 || !strings.Contains(out2.Reply, "2026-12-09") || !strings.Contains(out2.Reply, "Rp18.000") {
		t.Fatalf("turn 2 unexpected state: rows=%d reply=%q", len(store.rows), out2.Reply)
	}

	// Turn 3: query yesterday's expense summary -> must equal Rp18.000 only (Dec 10 lunch excluded)
	caller3 := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_3_1", "get_expense_summary", map[string]any{
					"from": "2026-12-09",
					"to":   "2026-12-09",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_3_2", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Berikut pengeluaran kemarin.",
				})
			},
		},
	}
	tctx3 := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran kemarin?", defaultTestCategories())
	out3, err := runReadToolLoop(context.Background(), caller3, store, tctx3, nil)
	if err != nil {
		t.Fatalf("turn 3 error = %v", err)
	}
	if !strings.Contains(out3.Reply, "9 Desember 2026") || !strings.Contains(out3.Reply, "Rp18.000") {
		t.Errorf("turn 3 reply = %q, want 9 Desember 2026 and Rp18.000", out3.Reply)
	}
	if strings.Contains(out3.Reply, "Rp25.000") || strings.Contains(out3.Reply, "Rp43.000") {
		t.Errorf("turn 3 yesterday summary leaked today's lunch: %s", out3.Reply)
	}

	// Turn 4: query full-month summary -> must equal Rp43.000 (25k + 18k) under Makan (100%)
	caller4 := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_4_1", "get_expense_summary", map[string]any{
					"from": "2026-12-01",
					"to":   "2026-12-31",
				})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_4_2", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Berikut total pengeluaran bulan ini.",
				})
			},
		},
	}
	tctx4 := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran bulan ini?", defaultTestCategories())
	out4, err := runReadToolLoop(context.Background(), caller4, store, tctx4, nil)
	if err != nil {
		t.Fatalf("turn 4 error = %v", err)
	}
	for _, want := range []string{"Desember 2026", "Rp43.000", "**Makan**: Rp43.000 (100%)"} {
		if !strings.Contains(out4.Reply, want) {
			t.Errorf("turn 4 reply missing %q: %s", want, out4.Reply)
		}
	}
}

func TestToolLoopCreateGuardsNegationSpeculativeAndMismatch(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)

	t.Run("negated_create_is_blocked", func(t *testing.T) {
		store := &fakeReadToolStore{categories: defaultTestCategories()}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_transaction", map[string]any{
						"type": "expense", "amount": 25000, "description": "Makan",
					})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, `"done":false`) {
						t.Fatalf("expected block, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "Baik, transaksi tidak dicatat.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "jangan catat makan 25rb", defaultTestCategories())
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.createCount != 0 {
			t.Errorf("createCount = %d, want 0", store.createCount)
		}
		if out.Reply != "Baik, transaksi tidak dicatat." {
			t.Errorf("reply = %q, want block note", out.Reply)
		}
	})

	t.Run("speculative_question_is_blocked", func(t *testing.T) {
		store := &fakeReadToolStore{categories: defaultTestCategories()}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_transaction", map[string]any{
						"type": "expense", "amount": 80000, "description": "Makan",
					})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, `"done":false`) || !strings.Contains(last.Content, "pengandaian") {
						t.Fatalf("expected speculative block, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "apakah makan 80rb boros?", defaultTestCategories())
		_, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.createCount != 0 {
			t.Errorf("createCount = %d, want 0", store.createCount)
		}
	})

	t.Run("amount_mismatch_rejects_then_retries", func(t *testing.T) {
		store := &fakeReadToolStore{categories: defaultTestCategories()}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_transaction", map[string]any{
						"type": "expense", "amount": 50000, "description": "Kopi",
					})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, `"done":false`) || !strings.Contains(last.Content, "Rp18.000") {
						t.Fatalf("expected amount mismatch reason, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "create_transaction", map[string]any{
						"type": "expense", "amount": 18000, "description": "Kopi",
					})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berhasil dicatat.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "catat kopi 18rb", defaultTestCategories())
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.createCount != 1 || !strings.Contains(out.Reply, "Rp18.000") {
			t.Errorf("createCount=%d reply=%q, want 1 and Rp18.000", store.createCount, out.Reply)
		}
	})

	t.Run("generic_description_is_rejected", func(t *testing.T) {
		store := &fakeReadToolStore{categories: defaultTestCategories()}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_transaction", map[string]any{
						"type": "expense", "amount": 50000, "description": "bayar",
					})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, `"done":false`) || !strings.Contains(last.Content, "Deskripsi terlalu umum") {
						t.Fatalf("expected generic description block, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
						"askUser":   "Bayar apa sebesar nominal itu?",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "bayar 50 ribu", defaultTestCategories())
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.createCount != 0 || out.Card.Type != "clarification" {
			t.Errorf("createCount=%d card=%+v, want 0 and clarification", store.createCount, out.Card)
		}
	})
}

func TestToolLoopCreateIdempotentAndMultiTransaction(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)

	t.Run("duplicate_create_is_idempotent", func(t *testing.T) {
		store := &fakeReadToolStore{categories: defaultTestCategories()}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return multiToolCallResponse(
						makeToolCall("tc_1", "create_transaction", map[string]any{
							"type": "expense", "amount": 18000, "description": "Kopi Susu",
						}),
						makeToolCall("tc_2", "create_transaction", map[string]any{
							"type": "expense", "amount": 18000, "description": "Kopi Susu",
						}),
					)
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, `"skipped":true`) {
						t.Fatalf("second create should be skipped=true, got %s", last.Content)
					}
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Dicatat.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "catat kopi susu 18rb", defaultTestCategories())
		tctx.MessageID = "msg-create-dup"
		tctx.WriteIntent = true
		if _, err := runReadToolLoop(context.Background(), caller, store, tctx, nil); err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.createCount != 1 {
			t.Errorf("createCount = %d, want 1", store.createCount)
		}
	})

	t.Run("multi_transaction_records_both", func(t *testing.T) {
		store := &fakeReadToolStore{categories: defaultTestCategories()}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return multiToolCallResponse(
						makeToolCall("tc_1", "create_transaction", map[string]any{
							"type": "expense", "amount": 25000, "description": "Makan",
						}),
						makeToolCall("tc_2", "create_transaction", map[string]any{
							"type": "expense", "amount": 18000, "description": "Kopi",
						}),
					)
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1", "res_2"},
						"note":      "Keduanya sudah dicatat.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "beli makan 25rb dan kopi 18rb", defaultTestCategories())
		tctx.MessageID = "msg-multi"
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.createCount != 2 {
			t.Fatalf("createCount = %d, want 2", store.createCount)
		}
		if out.Card.Type != "transaction_result" || len(out.Card.Items) != 2 || out.Card.Title != "2 transaksi dicatat" {
			t.Errorf("card = %+v, want transaction_result with 2 items and title '2 transaksi dicatat'", out.Card)
		}
		for _, want := range []string{"Makan", "Rp25.000", "Kopi", "Rp18.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("multi_transaction_batch_rejects_atomically", func(t *testing.T) {
		store := &fakeReadToolStore{categories: defaultTestCategories()}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return multiToolCallResponse(
						makeToolCall("tc_1", "create_transaction", map[string]any{
							"type": "expense", "amount": 20000, "description": "Kopi",
						}),
						makeToolCall("tc_2", "create_transaction", map[string]any{
							"type": "payable", "amount": 50000, "description": "Tagihan listrik",
						}),
					)
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, `"done":false`) {
						t.Fatalf("expected atomic batch block, got %s", last.Content)
					}
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{},
						"askUser":   "Tipe transaksi payable tidak didukung. Sebutkan tipe transaksi yang benar.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "beli kopi 20rb dan catat tagihan listrik 50rb", defaultTestCategories())
		tctx.MessageID = "msg-multi-reject"
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.createCount != 0 {
			t.Errorf("createCount = %d, want 0", store.createCount)
		}
		if out.Card.Type != "clarification" {
			t.Errorf("card type = %q, want clarification", out.Card.Type)
		}
	})
}

func TestIsCreateToolRequestRoutingBoundary(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{text: "catat makan siang 25rb", want: true},
		{text: "beli kopi 18rb", want: true},
		{text: "terima gaji 5jt", want: true},
		{text: "transfer 300rb dari BCA ke Cash", want: true},
		{text: "catat 25rb", want: true},
		{text: "jangan catat makan 25rb", want: true},
		{text: "apakah makan 80rb boros?", want: false},
		{text: "kalau beli hp 5jt bulan depan gimana?", want: false},
		{text: "berapa pengeluaran kemarin?", want: false},
		{text: "ubah budget jadi 2jt", want: false},
		{text: "hapus transaksi kopi", want: false},
		{text: "cek saldo", want: false},
		{text: "invoice mana yang belum dibayar?", want: false},
	}

	for _, tc := range tests {
		if got := isCreateToolRequest(tc.text); got != tc.want {
			t.Errorf("isCreateToolRequest(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestStep6ADomainReadToolsEndToEnd(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	cats := defaultTestCategories()

	t.Run("get_balances", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			accounts: []AccountDTO{
				{ID: "acc-bca", Name: "BCA", Type: "bank", Balance: 2500000},
				{ID: "acc-cash", Name: "Cash", Type: "cash", Balance: 350000},
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_balances", map[string]any{})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut saldo akun kamu.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "cek saldo", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "account_balance" {
			t.Errorf("Card.Type = %q, want account_balance", out.Card.Type)
		}
		for _, want := range []string{"Rp2.850.000", "BCA: Rp2.500.000", "Cash: Rp350.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("get_budget_status", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			budgetStatusFn: func(_ string) toolBudgetStatusData {
				return toolBudgetStatusData{
					PeriodLabel: "Desember 2026",
					Budget: &BudgetDTO{
						ID:           "bud-1",
						OverallLimit: 3000000,
						Spent:        1200000,
						Remaining:    1800000,
						Categories: []BudgetCategoryStatus{
							{CategoryID: "cat-makan", Name: "Makan", Limit: 1000000, Spent: 1200000, Remaining: -200000, Status: "exceeded"},
						},
					},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_budget_status", map[string]any{"period": "this_month"})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Status anggaran sudah saya cek.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "pengeluaran mana yang tidak sesuai anggaran?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "budget_status" {
			t.Errorf("Card.Type = %q, want budget_status", out.Card.Type)
		}
		for _, want := range []string{"Desember 2026", "Makan", "lebih Rp200.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("list_unpaid_invoices", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			unpaidInvoicesFn: func(_ string) []InvoiceDTO {
				return []InvoiceDTO{
					{
						ID:           "inv-1",
						Direction:    "payable",
						Counterparty: "PLN",
						Description:  "Listrik",
						Amount:       450000,
						DueDate:      "2026-12-08",
						IsOverdue:    true,
						DaysUntilDue: -2,
					},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "list_unpaid_invoices", map[string]any{"direction": "payable"})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Ini daftar tagihannya.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "tagihan saya yang belum dibayar?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.capturedDirection != "payable" {
			t.Errorf("capturedDirection = %q, want payable", store.capturedDirection)
		}
		if out.Card.Type != "invoice_list" {
			t.Errorf("Card.Type = %q, want invoice_list", out.Card.Type)
		}
		for _, want := range []string{"PLN", "Rp450.000", "lewat 2 hari"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("get_cash_flow_forecast", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			forecastFn: func() CashFlowForecastDTO {
				return CashFlowForecastDTO{
					Period:           PeriodDTO{Key: "2027-01", Label: "Januari 2027"},
					SufficientData:   true,
					MonthsAnalyzed:   3,
					BaselineIncome:   7000000,
					BaselineExpense:  4000000,
					EstimatedIncome:  7000000,
					EstimatedExpense: 4500000,
					EstimatedNet:     2500000,
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_cash_flow_forecast", map[string]any{})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Ini perkiraan arus kasnya.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "estimasi cash flow bulan depan", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "cash_flow_forecast" {
			t.Errorf("Card.Type = %q, want cash_flow_forecast", out.Card.Type)
		}
		for _, want := range []string{"Januari 2027", "Rp7.000.000", "surplus Rp2.500.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("compare_spending", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			compareFn: func(_ string) toolSpendingComparison {
				return toolSpendingComparison{
					Comparison: SpendingComparisonDTO{
						Period:   PeriodDTO{Key: "2026-12", Label: "Desember 2026"},
						Previous: PeriodDTO{Key: "2026-11", Label: "November 2026"},
						Current:  SummaryDTO{Expense: 1500000},
						Prior:    SummaryDTO{Expense: 1000000},
						Delta:    SummaryDTO{Expense: 500000},
						Categories: []CategoryDeltaDTO{
							{Name: "Makan", Current: 900000, Previous: 400000, Delta: 500000},
						},
					},
					Largest: LargestTransactionsDTO{
						Items: []TransactionDTO{{Description: "Dinner", Amount: 300000}},
					},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "compare_spending", map[string]any{"period": "this_month"})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut perbandingan pengeluarannya.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "mengapa pengeluaran bulan ini meningkat?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "spending_comparison" {
			t.Errorf("Card.Type = %q, want spending_comparison", out.Card.Type)
		}
		for _, want := range []string{"naik Rp500.000 (+50%)", "Makan", "Dinner"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("get_largest_transactions populates Observed", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			largestFn: func(_ string, _ string, _ *CategoryDTO, _ int) LargestTransactionsDTO {
				makan := "Makan"
				return LargestTransactionsDTO{
					Period: PeriodDTO{Key: "2026-12", Label: "Desember 2026"},
					Items: []TransactionDTO{
						{ID: "tx-big-1", Description: "Jam tangan fossil", Amount: 8000000, CategoryName: &makan, OccurredAt: "2026-12-01T10:00:00+07:00"},
					},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_largest_transactions", map[string]any{"period": "this_month", "type": "expense", "limit": 5})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut transaksi terbesarnya.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "transaksi paling besar bulan ini", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "largest_transaction" {
			t.Errorf("Card.Type = %q, want largest_transaction", out.Card.Type)
		}
		if _, ok := tctx.Observed["tx-big-1"]; !ok {
			t.Error("tctx.Observed missing tx-big-1 from get_largest_transactions")
		}
		for _, want := range []string{"Jam tangan fossil", "Rp8.000.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("get_unusual_spending", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			unusualFn: func(_ string, _ *CategoryDTO) UnusualSpendingDTO {
				return UnusualSpendingDTO{
					Period:         PeriodDTO{Key: "2026-12", Label: "Desember 2026"},
					SufficientData: true,
					MonthsAnalyzed: 4,
					Findings: []UnusualFinding{
						{CategoryName: "Makan", Message: "Rp1.500.000 (2.5x median Rp600.000)"},
					},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_unusual_spending", map[string]any{"period": "this_month"})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut hasil deteksi anomali.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "apakah ada pengeluaran tidak biasa bulan ini", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "unusual_spending" {
			t.Errorf("Card.Type = %q, want unusual_spending", out.Card.Type)
		}
		for _, want := range []string{"Makan", "Rp1.500.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})
}

func TestStep6APeriodValidationRejectAndRetry(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	cats := defaultTestCategories()

	t.Run("budget status bulan lalu rejects default this_month then retries", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			budgetStatusFn: func(_ string) toolBudgetStatusData {
				return toolBudgetStatusData{
					PeriodLabel: "November 2026",
					Budget: &BudgetDTO{
						OverallLimit: 2000000,
						Spent:        1500000,
						Remaining:    500000,
					},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_budget_status", map[string]any{})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, "2026-11-01 s/d 2026-11-30") {
						t.Fatalf("expected rejection pointing to November, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "get_budget_status", map[string]any{"period": "last_month"})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Status budget sudah siap.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "sisa budget bulan lalu?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.capturedPeriod != "2026-11-01..2026-11-30" {
			t.Errorf("capturedPeriod = %q, want 2026-11-01..2026-11-30", store.capturedPeriod)
		}
		if !strings.Contains(out.Reply, "November 2026") || !strings.Contains(out.Reply, "sisa Rp500.000") {
			t.Errorf("unexpected reply: %s", out.Reply)
		}
	})

	t.Run("largest kemarin rejects 7d then retries with 2026-12-09", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			largestFn: func(periodRaw, _ string, _ *CategoryDTO, _ int) LargestTransactionsDTO {
				return LargestTransactionsDTO{
					Period: PeriodDTO{Key: periodRaw, Label: "9 Desember 2026"},
					Items:  []TransactionDTO{{Description: "Servis", Amount: 250000, OccurredAt: "2026-12-09T11:00:00+07:00"}},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_largest_transactions", map[string]any{"period": "7d"})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, "2026-12-09 s/d 2026-12-09") {
						t.Fatalf("expected 2026-12-09 rejection, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "get_largest_transactions", map[string]any{"period": "2026-12-09"})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Ini transaksi terbesar kemarin.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "transaksi terbesar kemarin", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.capturedPeriod != "2026-12-09" {
			t.Errorf("capturedPeriod = %q, want 2026-12-09", store.capturedPeriod)
		}
		if !strings.Contains(out.Reply, "9 Desember 2026") || !strings.Contains(out.Reply, "Rp250.000") {
			t.Errorf("unexpected reply: %s", out.Reply)
		}
	})

	t.Run("largest jumat depan rejects ambiguous and asks user", func(t *testing.T) {
		store := &fakeReadToolStore{categories: cats}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_largest_transactions", map[string]any{"period": "this_month"})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, "ambigu") {
						t.Fatalf("expected ambiguous rejection, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
						"askUser":   "Tanggal pastinya kapan yang ingin dicek?",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "transaksi terbesar jumat depan", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "clarification" || !strings.Contains(out.Reply, "Tanggal pastinya") {
			t.Errorf("got reply=%q card=%+v, want clarification", out.Reply, out.Card)
		}
	})
}

func TestStep6AGuardRequiresReadBeforeFinishForDomainQuestions(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	cats := defaultTestCategories()
	store := &fakeReadToolStore{
		categories: cats,
		accounts:   []AccountDTO{{ID: "acc-1", Name: "Cash", Type: "cash", Balance: 500000}},
	}
	caller := &mockToolCaller{
		t: t,
		steps: []scriptedToolStep{
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_1", "finish", map[string]any{
					"resultIds": []string{},
					"note":      "Saldo kamu cukup.",
				})
			},
			func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, "Panggil tool baca") {
					t.Fatalf("expected read guard retry prompt, got %s", last.Content)
				}
				return toolCallResponse("tc_2", "get_balances", map[string]any{})
			},
			func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
				return toolCallResponse("tc_3", "finish", map[string]any{
					"resultIds": []string{"res_1"},
					"note":      "Ini saldo kamu.",
				})
			},
		},
	}
	tctx := newToolTurnContext(uuid.New(), now, loc, "cek saldo", cats)
	out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
	if err != nil {
		t.Fatalf("runReadToolLoop() error = %v", err)
	}
	if !strings.Contains(strings.Join(out.Trace, ","), "guard:require_read_retry") {
		t.Errorf("trace = %v, want guard:require_read_retry", out.Trace)
	}
	if !strings.Contains(out.Reply, "Rp500.000") {
		t.Errorf("reply = %q, want Rp500.000", out.Reply)
	}
}

func TestStep6BBudgetProposalToolAndGuards(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	cats := defaultTestCategories()

	activeBudgetStore := func(overall int64, allocs ...BudgetCategoryStatus) *fakeReadToolStore {
		return &fakeReadToolStore{
			categories: cats,
			budgetStatusFn: func(_ string) toolBudgetStatusData {
				return toolBudgetStatusData{
					PeriodLabel: "Desember 2026",
					Budget: &BudgetDTO{
						ID:           "bud-dec",
						OverallLimit: overall,
						Categories:   allocs,
					},
				}
			},
		}
	}

	t.Run("overall budget proposal creates pending proposal", func(t *testing.T) {
		store := activeBudgetStore(3000000)
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_budget_proposal", map[string]any{
						"amount":    4000000,
						"rationale": "Sesuaikan target bulan ini",
					})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Usulan sudah dibuat.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "ubah budget jadi 4jt", cats)
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.proposalCount != 1 {
			t.Fatalf("proposalCount = %d, want 1", store.proposalCount)
		}
		if store.lastProposalIn.Changes.OverallLimit == nil || *store.lastProposalIn.Changes.OverallLimit != 4000000 {
			t.Errorf("OverallLimit = %v, want 4000000", store.lastProposalIn.Changes.OverallLimit)
		}
		if out.Card.Type != "budget_proposal" {
			t.Errorf("Card.Type = %q, want budget_proposal", out.Card.Type)
		}
		for _, want := range []string{"Rp4.000.000", "setujui"} {
			if !strings.Contains(strings.ToLower(out.Reply), strings.ToLower(want)) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("category allocation proposal updates category and blocks exceeding overall", func(t *testing.T) {
		storeOK := activeBudgetStore(3000000, BudgetCategoryStatus{CategoryID: "cat-makan", Name: "Makan", Limit: 1000000})
		callerOK := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_budget_proposal", map[string]any{
						"amount":   1500000,
						"category": "Makan",
					})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Proposal kategori siap.",
					})
				},
			},
		}
		tctxOK := newToolTurnContext(uuid.New(), now, loc, "ubah budget makan jadi 1,5jt", cats)
		tctxOK.WriteIntent = true
		outOK, err := runReadToolLoop(context.Background(), callerOK, storeOK, tctxOK, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if storeOK.proposalCount != 1 || storeOK.lastProposalIn.Changes.Allocations == nil {
			t.Fatalf("expected 1 category allocation proposal, count=%d changes=%+v", storeOK.proposalCount, storeOK.lastProposalIn.Changes)
		}
		allocs := *storeOK.lastProposalIn.Changes.Allocations
		if len(allocs) != 1 || allocs[0].CategoryID != "cat-makan" || allocs[0].LimitAmount != 1500000 {
			t.Errorf("allocations = %+v, want cat-makan=1500000", allocs)
		}
		if !strings.Contains(outOK.Reply, "Makan") || !strings.Contains(outOK.Reply, "Rp1.500.000") {
			t.Errorf("unexpected reply: %s", outOK.Reply)
		}

		storeOver := activeBudgetStore(3000000,
			BudgetCategoryStatus{CategoryID: "cat-transport", Name: "Transportasi", Limit: 2000000},
			BudgetCategoryStatus{CategoryID: "cat-makan", Name: "Makan", Limit: 1000000},
		)
		callerOver := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_budget_proposal", map[string]any{
						"amount":   1500000,
						"category": "Makan",
					})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, "melebihi batas total") {
						t.Fatalf("expected allocation limit block, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
						"askUser":   "Total alokasi menjadi melebihi batas total. Mau naikkan batas total atau sesuaikan nominal kategori?",
					})
				},
			},
		}
		tctxOver := newToolTurnContext(uuid.New(), now, loc, "ubah budget makan jadi 1,5jt", cats)
		tctxOver.WriteIntent = true
		outOver, err := runReadToolLoop(context.Background(), callerOver, storeOver, tctxOver, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() over-limit error = %v", err)
		}
		if storeOver.proposalCount != 0 {
			t.Errorf("proposalCount = %d, want 0 when exceeding overall limit", storeOver.proposalCount)
		}
		if outOver.Card.Type != "clarification" {
			t.Errorf("Card.Type = %q, want clarification", outOver.Card.Type)
		}
	})

	t.Run("negated proposal creates nothing", func(t *testing.T) {
		store := activeBudgetStore(3000000)
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_budget_proposal", map[string]any{"amount": 4000000})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, `"done":false`) {
						t.Fatalf("expected negated block, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "Baik, budget tidak jadi diubah.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "jangan ubah budget jadi 4jt", cats)
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.proposalCount != 0 {
			t.Errorf("proposalCount = %d, want 0", store.proposalCount)
		}
		if out.Reply != "Baik, budget tidak jadi diubah." {
			t.Errorf("reply = %q, want refusal note", out.Reply)
		}
	})

	t.Run("speculative budget question creates nothing", func(t *testing.T) {
		store := activeBudgetStore(3000000)
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "create_budget_proposal", map[string]any{"amount": 4000000})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, "pengandaian") {
						t.Fatalf("expected speculative block, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "Itu masih simulasi, jadi budget tidak saya ubah.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "kalau budget jadi 4jt gimana?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.proposalCount != 0 {
			t.Errorf("proposalCount = %d, want 0", store.proposalCount)
		}
		if out.Card.Type != "recommendation" {
			t.Errorf("Card.Type = %q, want recommendation", out.Card.Type)
		}
	})

	t.Run("duplicate proposal in same turn is idempotent", func(t *testing.T) {
		store := activeBudgetStore(3000000)
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return multiToolCallResponse(
						ai.ToolCall{ID: "tc_1", Type: "function", Function: ai.ToolCallFunction{Name: "create_budget_proposal", Arguments: `{"amount":4000000}`}},
						ai.ToolCall{ID: "tc_2", Type: "function", Function: ai.ToolCallFunction{Name: "create_budget_proposal", Arguments: `{"amount":4000000}`}},
					)
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, `"skipped":true`) {
						t.Fatalf("expected second proposal call to return skipped:true, got %s", last.Content)
					}
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Proposal sudah disiapkan.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "ubah budget jadi 4jt", cats)
		tctx.MessageID = "msg-prop-idem"
		tctx.WriteIntent = true
		_, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.proposalCount != 1 {
			t.Errorf("proposalCount = %d, want 1", store.proposalCount)
		}
	})
}

func TestStep6BConsultationAdviceAndGroundingGuard(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	cats := defaultTestCategories()

	t.Run("general concept answers without read tool", func(t *testing.T) {
		store := &fakeReadToolStore{categories: cats}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
						"advice":    "Dana darurat adalah simpanan likuid untuk kebutuhan mendesak di luar anggaran rutin, idealnya setara beberapa bulan pengeluaran.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "apa itu dana darurat?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if !strings.Contains(out.Reply, "Dana darurat") {
			t.Errorf("unexpected reply: %s", out.Reply)
		}
	})

	t.Run("unsupported mutasi bank answers directly via finish advice", func(t *testing.T) {
		store := &fakeReadToolStore{categories: cats}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
						"advice":    "FISCA belum mendukung impor atau pencocokan otomatis dengan mutasi bank. Kamu bisa mengecek catatan transaksi di halaman Riwayat.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "cek mutasi bank", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if !strings.Contains(out.Reply, "mutasi bank") {
			t.Errorf("unexpected reply: %s", out.Reply)
		}
	})

	t.Run("data-backed consultation allows grounded tool and user Rp figures", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			accounts:   []AccountDTO{{ID: "acc-bca", Name: "BCA", Type: "bank", Balance: 2850000}},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_balances", map[string]any{})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut cek saldo untuk pertimbanganmu.",
						"advice":    "Dengan saldo Rp2.850.000, rencana pembelian Rp5.000.000 masih belum mencukupi tanpa menabung dulu.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "kalau beli hp 5jt bulan depan gimana?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "account_balance" {
			t.Errorf("Card.Type = %q, want account_balance", out.Card.Type)
		}
		for _, want := range []string{"Rp2.850.000", "Rp5.000.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("ungrounded rupiah without resultIds falls back safely", func(t *testing.T) {
		store := &fakeReadToolStore{categories: cats}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
						"advice":    "Saldo kamu saat ini Rp99.000.000.",
					})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, "Jangan mengarang nominal rupiah") {
						t.Fatalf("expected grounding retry reminder, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
						"advice":    "Perkiraan dana tersedia Rp88.000.000.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "apakah tabungan saya cukup?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if !strings.Contains(strings.Join(out.Trace, ","), "guard:ungrounded_advice_retry") {
			t.Errorf("trace = %v, want guard:ungrounded_advice_retry", out.Trace)
		}
		if out.Card.Title != "Angka belum terverifikasi" || strings.Contains(out.Reply, "Rp88.000.000") {
			t.Errorf("expected unverified fallback without leaked amount, got card=%+v reply=%q", out.Card, out.Reply)
		}
	})

	t.Run("ungrounded advice dropped while keeping verified resultIds", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			accounts:   []AccountDTO{{ID: "acc-bca", Name: "BCA", Type: "bank", Balance: 2850000}},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_balances", map[string]any{})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Saldo sudah saya cek.",
						"advice":    "Kamu punya tambahan Rp99.000.000 di luar rekening.",
					})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Saldo sudah saya cek.",
						"advice":    "Dana aman sekitar Rp99.000.000.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "apakah saldo saya cukup?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "account_balance" {
			t.Errorf("Card.Type = %q, want account_balance", out.Card.Type)
		}
		if !strings.Contains(out.Reply, "Rp2.850.000") || strings.Contains(out.Reply, "Rp99.000.000") {
			t.Errorf("expected verified balance kept and fabricated advice dropped, got %q", out.Reply)
		}
	})

	t.Run("data question with finish advice and zero read calls triggers read guard", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			summaryFn: func(r period.Range, _ period.DateRange, _ *CategoryDTO) toolExpenseSummary {
				return toolExpenseSummary{
					Period:  periodDTO(r),
					Summary: SummaryDTO{Expense: 45000, Net: -45000},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "finish", map[string]any{
						"resultIds": []string{},
						"note":      "",
						"advice":    "Kemarin tidak ada pengeluaran besar.",
					})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, "Panggil tool baca") {
						t.Fatalf("expected require_read_retry, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "get_expense_summary", map[string]any{"from": "2026-12-09", "to": "2026-12-09"})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Ini ringkasannya.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran kemarin?", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if !strings.Contains(strings.Join(out.Trace, ","), "guard:require_read_retry") {
			t.Errorf("trace = %v, want guard:require_read_retry", out.Trace)
		}
		if !strings.Contains(out.Reply, "Rp45.000") {
			t.Errorf("reply = %q, want Rp45.000", out.Reply)
		}
	})
}

func TestAssistantInsightToolsAndPaydayCycle(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 10, 15)
	cats := defaultTestCategories()

	t.Run("get_burn_rate formats negative projected end balance and allows grounded advice", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			burnRateFn: func() BurnRateDTO {
				days := 8
				depletion := "2026-12-18"
				return BurnRateDTO{
					Period:                 PeriodDTO{Key: "2026-11-16..2026-12-15", Label: "16 Nov - 15 Des 2026"},
					PaydayDay:              16,
					NextPaydayDate:         "2026-12-16",
					TotalDays:              30,
					DaysElapsed:            25,
					DaysRemaining:          5,
					CurrentBalance:         1_200_000,
					PeriodExpense:          3_750_000,
					ScheduledPayables:      300_000,
					DailyBurnRate:          150_000,
					SafeDailySpend:         180_000,
					ProjectedEndBalance:    -150_000,
					DaysUntilDepletion:     &days,
					EstimatedDepletionDate: &depletion,
					Status:                 "deficit",
					BasisNote:              "Dihitung dari pengeluaran 25 hari berjalan.",
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_burn_rate", map[string]any{})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					if len(req.Messages) == 0 || !strings.Contains(req.Messages[0].Content, "get_burn_rate") {
						t.Fatalf("system prompt should advertise get_burn_rate")
					}
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut kondisi burn rate kamu.",
						"advice":    "Agar tidak defisit Rp150.000, jaga belanja harian di bawah Rp180.000.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "berapa burn rate siklus ini?", cats)
		tctx.PaydayDay = 16
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "burn_rate" || out.Card.BurnRate == nil {
			t.Fatalf("unexpected card = %+v", out.Card)
		}
		if !strings.Contains(out.Reply, "Rp150.000") || !strings.Contains(out.Reply, "Rp180.000") || !strings.Contains(out.Reply, "defisit Rp150.000") {
			t.Errorf("unexpected burn rate reply: %s", out.Reply)
		}
	})

	t.Run("get_financial_health formats runway dti and savings rate", func(t *testing.T) {
		runway := 4.5
		dti := 0.12
		sr := 0.25
		store := &fakeReadToolStore{
			categories: cats,
			healthFn: func() FinancialHealthDTO {
				return FinancialHealthDTO{
					Period:          PeriodDTO{Key: "2026-12", Label: "Desember 2026"},
					PaydayDay:       1,
					OverallStatus:   "fair",
					SufficientData:  true,
					CompletedCycles: 3,
					EmergencyFund: EmergencyFundMetricDTO{
						LiquidBalance:         18_000_000,
						AverageMonthlyExpense: 4_000_000,
						RunwayMonths:          &runway,
						TargetMonths:          6,
						RecommendedFund:       24_000_000,
						Shortfall:             6_000_000,
						Status:                "adequate",
					},
					DebtRatio: DebtRatioMetricDTO{
						TotalUnpaidPayables:  1_200_000,
						AverageMonthlyIncome: 10_000_000,
						DebtToIncomeRatio:    &dti,
						HealthyThreshold:     0.30,
						Status:               "healthy",
					},
					SavingsRate: SavingsRateMetricDTO{
						PeriodIncome:  10_000_000,
						PeriodExpense: 7_500_000,
						PeriodNet:     2_500_000,
						Rate:          &sr,
						TargetRate:    0.20,
						Status:        "healthy",
					},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_financial_health", map[string]any{})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Ini ringkasan kesehatan keuanganmu.",
						"advice":    "Tambahkan dana darurat sebesar Rp6.000.000 secara bertahap agar mencapai target 6 bulan.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "cek kesehatan keuangan saya", cats)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if out.Card.Type != "financial_health" || out.Card.FinancialHealth == nil {
			t.Fatalf("unexpected card = %+v", out.Card)
		}
		for _, want := range []string{"4.5 bulan", "12.0%", "25.0%", "Rp6.000.000"} {
			if !strings.Contains(out.Reply, want) {
				t.Errorf("health reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("get_alerts renders both active and empty alert states", func(t *testing.T) {
		amt := int64(350_000)
		storeWithItems := &fakeReadToolStore{
			categories: cats,
			alertsFn: func() AlertsSummaryDTO {
				return AlertsSummaryDTO{
					Period:        PeriodDTO{Key: "2026-12", Label: "Desember 2026"},
					CriticalCount: 1,
					DailyLogging:  DailyLoggingStatusDTO{LoggedToday: false},
					Items: []AlertItemDTO{
						{
							ID:       "payable_overdue",
							Category: "payable",
							Severity: "critical",
							Title:    "Tagihan listrik lewat jatuh tempo",
							Message:  "Total Rp350.000 sudah melewati jatuh tempo.",
							Amount:   &amt,
						},
					},
				}
			},
		}
		caller1 := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_alerts", map[string]any{})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut daftar pengingat saat ini.",
					})
				},
			},
		}
		tctx1 := newToolTurnContext(uuid.New(), now, loc, "ada peringatan hari ini?", cats)
		out1, err := runReadToolLoop(context.Background(), caller1, storeWithItems, tctx1, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop(alerts non-empty) error = %v", err)
		}
		if out1.Card.Type != "alerts_summary" || !strings.Contains(out1.Reply, "[Kritis]") || !strings.Contains(out1.Reply, "Rp350.000") {
			t.Errorf("unexpected alerts reply: %s (card=%+v)", out1.Reply, out1.Card)
		}

		storeEmpty := &fakeReadToolStore{
			categories: cats,
			alertsFn: func() AlertsSummaryDTO {
				return AlertsSummaryDTO{
					Period:       PeriodDTO{Key: "2026-12", Label: "Desember 2026"},
					DailyLogging: DailyLoggingStatusDTO{LoggedToday: true},
					Items:        []AlertItemDTO{},
				}
			},
		}
		caller2 := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_alerts", map[string]any{})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "",
					})
				},
			},
		}
		tctx2 := newToolTurnContext(uuid.New(), now, loc, "ada peringatan hari ini?", cats)
		out2, err := runReadToolLoop(context.Background(), caller2, storeEmpty, tctx2, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop(alerts empty) error = %v", err)
		}
		if !strings.Contains(out2.Reply, "Tidak ada peringatan mendesak") || !strings.Contains(out2.Reply, "sudah tercatat") {
			t.Errorf("unexpected empty alerts reply: %s", out2.Reply)
		}
	})

	t.Run("payday cycle 16 rejects calendar range and resolves cycle dates", func(t *testing.T) {
		store := &fakeReadToolStore{
			categories: cats,
			summaryFn: func(r period.Range, _ period.DateRange, _ *CategoryDTO) toolExpenseSummary {
				return toolExpenseSummary{
					Period:  periodDTO(r),
					Summary: SummaryDTO{Expense: 420_000, Net: -420_000},
				}
			},
		}
		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					sys := req.Messages[0].Content
					if !strings.Contains(sys, "2026-11-16 s/d 2026-12-15") {
						t.Fatalf("system prompt missing payday 16 active cycle dates: %s", sys)
					}
					return toolCallResponse("tc_1", "get_expense_summary", map[string]any{
						"from": "2026-12-01",
						"to":   "2026-12-31",
					})
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					last := req.Messages[len(req.Messages)-1]
					if !strings.Contains(last.Content, "2026-11-16 s/d 2026-12-15") {
						t.Fatalf("expected payday rejection hint, got %s", last.Content)
					}
					return toolCallResponse("tc_2", "get_expense_summary", map[string]any{
						"from": "2026-11-16",
						"to":   "2026-12-15",
					})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_3", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut ringkasannya.",
					})
				},
			},
		}
		tctx := newToolTurnContext(uuid.New(), now, loc, "berapa pengeluaran siklus ini?", cats)
		tctx.PaydayDay = 16
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop(payday 16) error = %v", err)
		}
		if store.capturedSpan.From != "2026-11-16" || store.capturedSpan.To != "2026-12-15" {
			t.Errorf("capturedSpan = %+v, want 2026-11-16..2026-12-15", store.capturedSpan)
		}
		if !strings.Contains(out.Reply, "Rp420.000") {
			t.Errorf("reply missing Rp420.000: %s", out.Reply)
		}

		// Also verify get_budget_status enforces payday 16 cycle key.
		budgetCaller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_1", "get_budget_status", map[string]any{"period": "this_month"})
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_2", "finish", map[string]any{
						"resultIds": []string{"res_1"},
						"note":      "Berikut status budget siklus ini.",
					})
				},
			},
		}
		budgetTctx := newToolTurnContext(uuid.New(), now, loc, "cek budget bulan ini", cats)
		budgetTctx.PaydayDay = 16
		if _, err := runReadToolLoop(context.Background(), budgetCaller, store, budgetTctx, nil); err != nil {
			t.Fatalf("runReadToolLoop(budget payday 16) error = %v", err)
		}
		if store.capturedPeriod != "2026-11-16..2026-12-15" {
			t.Errorf("budget capturedPeriod = %q, want 2026-11-16..2026-12-15", store.capturedPeriod)
		}
	})
}

type concurrentReadFakeStore struct {
	*fakeReadToolStore
	expectedParallel  int32
	arrived           atomic.Int32
	active            atomic.Int32
	peak              atomic.Int32
	readFinished      atomic.Int32
	createSawFinished atomic.Int32
	readyOnce         sync.Once
	ready             chan struct{}
}

func newConcurrentReadFakeStore(base *fakeReadToolStore, expectedParallel int32) *concurrentReadFakeStore {
	return &concurrentReadFakeStore{
		fakeReadToolStore: base,
		expectedParallel:  expectedParallel,
		ready:             make(chan struct{}),
	}
}

func (s *concurrentReadFakeStore) CanRunConcurrentReads() bool { return true }

func (s *concurrentReadFakeStore) enterRead(ctx context.Context) func() {
	cur := s.active.Add(1)
	for {
		prev := s.peak.Load()
		if cur <= prev || s.peak.CompareAndSwap(prev, cur) {
			break
		}
	}
	if s.expectedParallel > 1 {
		if s.arrived.Add(1) >= s.expectedParallel {
			s.readyOnce.Do(func() { close(s.ready) })
		}
		select {
		case <-s.ready:
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	return func() {
		s.readFinished.Add(1)
		s.active.Add(-1)
	}
}

func (s *concurrentReadFakeStore) ListAccounts(ctx context.Context) ([]AccountDTO, error) {
	leave := s.enterRead(ctx)
	defer leave()
	return s.fakeReadToolStore.ListAccounts(ctx)
}

func (s *concurrentReadFakeStore) BurnRate(ctx context.Context) (BurnRateDTO, error) {
	leave := s.enterRead(ctx)
	defer leave()
	return s.fakeReadToolStore.BurnRate(ctx)
}

func (s *concurrentReadFakeStore) Alerts(ctx context.Context) (AlertsSummaryDTO, error) {
	leave := s.enterRead(ctx)
	defer leave()
	return s.fakeReadToolStore.Alerts(ctx)
}

func (s *concurrentReadFakeStore) CreateTransaction(_ context.Context, in CreateTransactionInput, requestID string) (TransactionDTO, []Warning, bool, error) {
	s.createSawFinished.Store(s.readFinished.Load())
	return s.fakeReadToolStore.CreateTransaction(context.Background(), in, requestID)
}

func TestRunReadToolLoopParallelizesConcurrentReadTools(t *testing.T) {
	now, loc := testWIBTime(2026, time.December, 12, 10)
	cats := defaultTestCategories()
	accs := []AccountDTO{{ID: "acc-cash", Name: "Cash", Type: "cash", Balance: 500_000}}
	periodDTO := PeriodDTO{Key: "2026-12", Label: "Desember 2026"}

	t.Run("batched read tools execute concurrently and preserve trace order", func(t *testing.T) {
		store := newConcurrentReadFakeStore(&fakeReadToolStore{
			categories: cats,
			accounts:   accs,
			burnRateFn: func() BurnRateDTO {
				return BurnRateDTO{
					Period:              periodDTO,
					PaydayDay:           1,
					NextPaydayDate:      "2027-01-01",
					DaysElapsed:         12,
					DaysRemaining:       20,
					CurrentBalance:      500_000,
					PeriodExpense:       120_000,
					DailyBurnRate:       10_000,
					SafeDailySpend:      25_000,
					ProjectedEndBalance: 300_000,
					Status:              "safe",
				}
			},
			alertsFn: func() AlertsSummaryDTO {
				return AlertsSummaryDTO{
					Period:       periodDTO,
					DailyLogging: DailyLoggingStatusDTO{LoggedToday: false},
					Cashflow:     CashflowAlertSummaryDTO{Status: "safe"},
				}
			},
		}, 3)

		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return multiToolCallResponse(
						makeToolCall("tc_1", "get_balances", map[string]any{}),
						makeToolCall("tc_2", "get_burn_rate", map[string]any{}),
						makeToolCall("tc_3", "get_alerts", map[string]any{}),
					)
				},
				func(t *testing.T, req ai.ToolChatRequest) ai.ToolChatResponse {
					toolIDs := make([]string, 0, 3)
					for _, msg := range req.Messages {
						if msg.Role != "tool" {
							continue
						}
						var payload map[string]any
						if err := json.Unmarshal([]byte(msg.Content), &payload); err != nil {
							t.Fatalf("unmarshal tool payload: %v", err)
						}
						resID, _ := payload["resultId"].(string)
						toolIDs = append(toolIDs, resID)
					}
					if strings.Join(toolIDs, ",") != "res_1,res_2,res_3" {
						t.Fatalf("parallel resultIds = %v, want [res_1 res_2 res_3]", toolIDs)
					}
					return toolCallResponse("tc_4", "finish", map[string]any{
						"resultIds": []string{"res_1", "res_2", "res_3"},
						"note":      "Berikut saldo, burn rate, dan peringatan Anda.",
					})
				},
			},
		}

		tctx := newToolTurnContext(uuid.New(), now, loc, "cek saldo, burn rate, dan peringatan saya", cats)
		tctx.setAccounts(accs)
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop() error = %v", err)
		}
		if store.peak.Load() < 2 {
			t.Fatalf("peak concurrent reads = %d, want >= 2", store.peak.Load())
		}
		if tctx.ReadCalls != 3 {
			t.Errorf("ReadCalls = %d, want 3", tctx.ReadCalls)
		}
		wantTrace := "tool_loop,tool:get_balances,tool:get_burn_rate,tool:get_alerts,tool:finish"
		if strings.Join(out.Trace, ",") != wantTrace {
			t.Errorf("Trace = %v, want [%s]", out.Trace, wantTrace)
		}
		if !validToolMessageSequence(out.Messages) {
			t.Errorf("persisted tool messages sequence is invalid: %+v", out.Messages)
		}
		for _, want := range []string{"Rp500.000", "Rp10.000", "catatan"} {
			if !strings.Contains(strings.ToLower(out.Reply), strings.ToLower(want)) {
				t.Errorf("reply missing %q: %s", want, out.Reply)
			}
		}
	})

	t.Run("mixed leading reads finish before trailing write tool runs", func(t *testing.T) {
		store := newConcurrentReadFakeStore(&fakeReadToolStore{
			categories: cats,
			accounts:   accs,
		}, 2)

		caller := &mockToolCaller{
			t: t,
			steps: []scriptedToolStep{
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return multiToolCallResponse(
						makeToolCall("tc_1", "get_burn_rate", map[string]any{}),
						makeToolCall("tc_2", "get_alerts", map[string]any{}),
						makeToolCall("tc_3", "create_transaction", map[string]any{
							"type":        "expense",
							"amount":      25000,
							"description": "Makan siang",
							"category":    "Makan",
							"account":     "Cash",
						}),
					)
				},
				func(_ *testing.T, _ ai.ToolChatRequest) ai.ToolChatResponse {
					return toolCallResponse("tc_4", "finish", map[string]any{
						"resultIds": []string{"res_3"},
						"note":      "Transaksi sudah dicatat.",
					})
				},
			},
		}

		tctx := newToolTurnContext(uuid.New(), now, loc, "catat makan siang 25rb di cash", cats)
		tctx.setAccounts(accs)
		tctx.WriteIntent = true
		out, err := runReadToolLoop(context.Background(), caller, store, tctx, nil)
		if err != nil {
			t.Fatalf("runReadToolLoop(mixed) error = %v", err)
		}
		if store.peak.Load() < 2 {
			t.Fatalf("peak concurrent reads = %d, want >= 2", store.peak.Load())
		}
		if got := store.createSawFinished.Load(); got != 2 {
			t.Fatalf("createSawFinished = %d, want 2 (leading reads must complete before write starts)", got)
		}
		wantTrace := "tool_loop,tool:get_burn_rate,tool:get_alerts,tool:create_transaction,tool:finish"
		if strings.Join(out.Trace, ",") != wantTrace {
			t.Errorf("Trace = %v, want [%s]", out.Trace, wantTrace)
		}
		if !validToolMessageSequence(out.Messages) {
			t.Errorf("persisted tool messages sequence is invalid: %+v", out.Messages)
		}
	})
}
