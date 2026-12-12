package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/errgroup"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

const (
	maxReadToolSteps             = 6
	maxReadGuardRetries          = 1
	defaultToolTxLimit           = 20
	maxToolTxLimit               = 50
	maxModelContextTxRows        = 20
	maxRenderTxRows              = 10
	maxToolHistoryMessages       = 10
	maxPersistedToolTxItems      = 5
	maxPersistedToolContentRunes = 1200
)

var (
	explicitISODateRe = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
	writeNegationRe   = regexp.MustCompile(`^(?:jangan|tidak|nggak|gak|ga|enggak|bukan|batal)$`)
	clauseSplitRe     = regexp.MustCompile(`[.,;!?\n]+|\btapi\b`)
	deleteVerbRe      = regexp.MustCompile(`^(?:(?:di)?hapus(?:kan)?|buang|hilangkan|batalkan|void)$`)
	updateVerbRe      = regexp.MustCompile(`^(?:(?:di)?ubah|(?:di)?rubah|(?:di)?ganti|edit|koreksi|perbaiki|seharusnya|harusnya)$`)
	createVerbRe      = regexp.MustCompile(`^(?:catat|beli|bayar|jajan|makan|minum|terima|gaji|tambah|tambahkan|abis|habis|keluar|transfer|nabung|pindah|isi|topup)$`)
)

type persistedToolTurn struct {
	Trace    []string         `json:"trace"`
	Messages []ai.ToolMessage `json:"messages,omitempty"`
}

type plainHistoryMessage struct {
	Role string
	Text string
}

type toolCaller interface {
	Available() bool
	ChatWithTools(ctx context.Context, req ai.ToolChatRequest) (ai.ToolChatResponse, error)
}

type assistantToolStore interface {
	ListCategories(ctx context.Context) ([]CategoryDTO, error)
	ListAccounts(ctx context.Context) ([]AccountDTO, error)
	ExpenseSummary(ctx context.Context, r period.Range, dr period.DateRange, category *CategoryDTO) (toolExpenseSummary, error)
	ListTransactions(ctx context.Context, r *period.Range, dr *period.DateRange, category *CategoryDTO, query string, limit int) ([]TransactionDTO, error)
	BudgetStatus(ctx context.Context, periodRaw string) (toolBudgetStatusData, error)
	ListUnpaidInvoices(ctx context.Context, direction string) ([]InvoiceDTO, error)
	CashFlowForecast(ctx context.Context) (CashFlowForecastDTO, error)
	CompareSpending(ctx context.Context, periodRaw string) (toolSpendingComparison, error)
	LargestTransactions(ctx context.Context, periodRaw, txType string, category *CategoryDTO, limit int) (LargestTransactionsDTO, error)
	UnusualSpending(ctx context.Context, periodRaw string, category *CategoryDTO) (UnusualSpendingDTO, error)
	BurnRate(ctx context.Context) (BurnRateDTO, error)
	FinancialHealth(ctx context.Context) (FinancialHealthDTO, error)
	Alerts(ctx context.Context) (AlertsSummaryDTO, error)
	CreateTransaction(ctx context.Context, in CreateTransactionInput, requestID string) (TransactionDTO, []Warning, bool, error)
	DeleteTransaction(ctx context.Context, targetID, reason, requestID string) (TransactionDTO, bool, error)
	UpdateTransaction(ctx context.Context, targetID string, in UpdateTransactionInput, requestID string) (TransactionDTO, bool, error)
	CreateBudgetProposal(ctx context.Context, in CreateProposalInput, requestID string) (BudgetProposalDTO, bool, error)
}

type concurrentReadToolStore interface {
	CanRunConcurrentReads() bool
}

func canRunConcurrentReadTools(store assistantToolStore) bool {
	c, ok := store.(concurrentReadToolStore)
	return ok && c.CanRunConcurrentReads()
}

type serviceToolStore struct {
	s      *Service
	q      *generated.Queries
	userID uuid.UUID
}

func (st serviceToolStore) CanRunConcurrentReads() bool {
	return st.s != nil && st.s.canRunConcurrentReads(st.q)
}

func (st serviceToolStore) ListCategories(ctx context.Context) ([]CategoryDTO, error) {
	return st.s.ListCategories(ctx, st.q, st.userID, "")
}

func (st serviceToolStore) ListAccounts(ctx context.Context) ([]AccountDTO, error) {
	return st.s.ListAccounts(ctx, st.q, st.userID)
}

func (st serviceToolStore) ExpenseSummary(ctx context.Context, r period.Range, _ period.DateRange, category *CategoryDTO) (toolExpenseSummary, error) {
	if category != nil {
		cats, err := st.s.categoryBreakdown(ctx, st.q, st.userID, r)
		if err != nil {
			return toolExpenseSummary{}, err
		}
		out := toolExpenseSummary{
			Period:           periodDTO(r),
			FilteredCategory: category.Name,
		}
		for _, c := range cats {
			if c.CategoryID != nil && *c.CategoryID == category.ID {
				out.FilteredTotal = c.Total
				out.FilteredCount = c.TransactionCount
				out.Summary = SummaryDTO{Expense: c.Total, Net: -c.Total}
				out.Categories = []CategorySpendDTO{c}
				return out, nil
			}
		}
		return out, nil
	}

	var (
		sum  SummaryDTO
		cats []CategorySpendDTO
	)
	if err := st.s.runParallel(ctx, st.q,
		func(gctx context.Context) error {
			var err error
			sum, err = totalsFor(gctx, st.q, st.userID, r)
			return err
		},
		func(gctx context.Context) error {
			var err error
			cats, err = st.s.categoryBreakdown(gctx, st.q, st.userID, r)
			return err
		},
	); err != nil {
		return toolExpenseSummary{}, err
	}

	return toolExpenseSummary{
		Period:     periodDTO(r),
		Summary:    sum,
		Categories: cats,
	}, nil
}

func (st serviceToolStore) ListTransactions(ctx context.Context, _ *period.Range, dr *period.DateRange, category *CategoryDTO, query string, limit int) ([]TransactionDTO, error) {
	in := ListTransactionsInput{
		Q:     strings.TrimSpace(query),
		Limit: limit,
	}
	if dr != nil {
		in.Period = dr.PeriodKey()
	}
	if category != nil {
		in.CategoryID = category.ID
	}
	page, err := st.s.ListTransactions(ctx, st.q, st.userID, in)
	if err != nil {
		return nil, err
	}
	return page.Items, nil
}

func (st serviceToolStore) BudgetStatus(ctx context.Context, periodRaw string) (toolBudgetStatusData, error) {
	return st.s.loadBudgetStatusData(ctx, st.q, st.userID, periodRaw)
}

func (st serviceToolStore) ListUnpaidInvoices(ctx context.Context, direction string) ([]InvoiceDTO, error) {
	return st.s.ListInvoices(ctx, st.q, st.userID, ListInvoicesInput{
		Direction: direction,
		Status:    "unpaid",
		Limit:     50,
	})
}

func (st serviceToolStore) CashFlowForecast(ctx context.Context) (CashFlowForecastDTO, error) {
	return st.s.CashFlowForecast(ctx, st.q, st.userID)
}

func (st serviceToolStore) CompareSpending(ctx context.Context, periodRaw string) (toolSpendingComparison, error) {
	var (
		comp    SpendingComparisonDTO
		largest LargestTransactionsDTO
	)
	if err := st.s.runParallel(ctx, st.q,
		func(gctx context.Context) error {
			var err error
			comp, err = st.s.SpendingComparison(gctx, st.q, st.userID, periodRaw)
			return err
		},
		func(gctx context.Context) error {
			var err error
			largest, err = st.s.LargestTransactions(gctx, st.q, st.userID, periodRaw, "expense", "", 5)
			return err
		},
	); err != nil {
		return toolSpendingComparison{}, err
	}
	return toolSpendingComparison{Comparison: comp, Largest: largest}, nil
}

func (st serviceToolStore) LargestTransactions(ctx context.Context, periodRaw, txType string, category *CategoryDTO, limit int) (LargestTransactionsDTO, error) {
	catID := ""
	if category != nil {
		catID = category.ID
	}
	return st.s.LargestTransactions(ctx, st.q, st.userID, periodRaw, txType, catID, limit)
}

func (st serviceToolStore) UnusualSpending(ctx context.Context, periodRaw string, category *CategoryDTO) (UnusualSpendingDTO, error) {
	catID := ""
	if category != nil {
		catID = category.ID
	}
	return st.s.UnusualSpending(ctx, st.q, st.userID, periodRaw, catID)
}

func (st serviceToolStore) BurnRate(ctx context.Context) (BurnRateDTO, error) {
	return st.s.BurnRate(ctx, st.q, st.userID)
}

func (st serviceToolStore) FinancialHealth(ctx context.Context) (FinancialHealthDTO, error) {
	return st.s.FinancialHealth(ctx, st.q, st.userID)
}

func (st serviceToolStore) Alerts(ctx context.Context) (AlertsSummaryDTO, error) {
	return st.s.Alerts(ctx, st.q, st.userID)
}

func (st serviceToolStore) CreateTransaction(ctx context.Context, in CreateTransactionInput, requestID string) (TransactionDTO, []Warning, bool, error) {
	var warnings []Warning
	tx, skipped, err := runIdempotentToolWrite(ctx, st, "assistant_tool:create", requestID, func(txQ *generated.Queries) (TransactionDTO, error) {
		learnedWarning := st.s.applyLearnedCategorySuggestion(ctx, txQ, st.userID, &in)
		created, txWarnings, err := st.s.CreateTransaction(ctx, txQ, st.userID, in, WriteContext{
			Actor:     "ai",
			RequestID: requestID,
		})
		if err != nil {
			return TransactionDTO{}, err
		}
		if learnedWarning != nil {
			warnings = append([]Warning{*learnedWarning}, txWarnings...)
		} else {
			warnings = txWarnings
		}
		return created, nil
	})
	return tx, warnings, skipped, err
}

func (st serviceToolStore) DeleteTransaction(ctx context.Context, targetID, reason, requestID string) (TransactionDTO, bool, error) {
	return runIdempotentToolWrite(ctx, st, "assistant_tool:delete", requestID, func(txQ *generated.Queries) (TransactionDTO, error) {
		return st.s.VoidTransaction(ctx, txQ, st.userID, targetID, reason, WriteContext{
			Actor:     "ai",
			RequestID: requestID,
		})
	})
}

func (st serviceToolStore) UpdateTransaction(ctx context.Context, targetID string, in UpdateTransactionInput, requestID string) (TransactionDTO, bool, error) {
	return runIdempotentToolWrite(ctx, st, "assistant_tool:update", requestID, func(txQ *generated.Queries) (TransactionDTO, error) {
		return st.s.UpdateTransaction(ctx, txQ, st.userID, targetID, in, WriteContext{
			Actor:     "ai",
			RequestID: requestID,
		})
	})
}

func (st serviceToolStore) CreateBudgetProposal(ctx context.Context, in CreateProposalInput, requestID string) (BudgetProposalDTO, bool, error) {
	return runIdempotentToolWrite(ctx, st, "assistant_tool:budget_proposal", requestID, func(txQ *generated.Queries) (BudgetProposalDTO, error) {
		return st.s.CreateProposal(ctx, txQ, st.userID, in, WriteContext{
			Actor:     "ai",
			RequestID: requestID,
		})
	})
}

func (st serviceToolStore) runWriteTx(ctx context.Context, fn func(txQ *generated.Queries) error) error {
	if st.s != nil && st.s.canRunConcurrentReads(st.q) {
		return st.s.WithTx(ctx, fn)
	}
	return fn(st.q)
}

func runIdempotentToolWrite[T any](
	ctx context.Context,
	st serviceToolStore,
	endpoint, requestID string,
	fn func(txQ *generated.Queries) (T, error),
) (T, bool, error) {
	var (
		out     T
		skipped bool
	)
	err := st.runWriteTx(ctx, func(txQ *generated.Queries) error {
		uid := pgUUIDValue(st.userID)
		rows, err := txQ.ReserveIdempotencyKey(ctx, generated.ReserveIdempotencyKeyParams{
			UserID:      uid,
			Key:         requestID,
			Endpoint:    endpoint,
			RequestHash: requestID,
		})
		if err != nil {
			return mapDBError(err)
		}
		if rows == 0 {
			skipped = true
			if prev, getErr := txQ.GetIdempotencyKey(ctx, generated.GetIdempotencyKeyParams{
				UserID:   uid,
				Key:      requestID,
				Endpoint: endpoint,
			}); getErr == nil && len(prev.ResponseBody) > 0 {
				var recovered T
				if jsonErr := json.Unmarshal(prev.ResponseBody, &recovered); jsonErr == nil {
					out = recovered
				}
			}
			return nil
		}

		res, err := fn(txQ)
		if err != nil {
			return err
		}
		body, err := json.Marshal(res)
		if err != nil {
			return err
		}
		if err := txQ.CompleteIdempotencyKey(ctx, generated.CompleteIdempotencyKeyParams{
			StatusCode:   200,
			ResponseBody: body,
			UserID:       uid,
			Key:          requestID,
			Endpoint:     endpoint,
		}); err != nil {
			return mapDBError(err)
		}
		out = res
		return nil
	})
	return out, skipped, err
}

type toolExpenseSummary struct {
	Period           PeriodDTO
	Summary          SummaryDTO
	Categories       []CategorySpendDTO
	FilteredCategory string
	FilteredTotal    int64
	FilteredCount    int64
}

type toolTransactionList struct {
	Period   PeriodDTO
	Category string
	Items    []TransactionDTO
}

type toolWriteRecord struct {
	ResultID string
	Action   string
	TargetID string
}

type toolWriteResult struct {
	Action  string
	Before  TransactionDTO
	After   TransactionDTO
	Skipped bool
}

type toolCreateResult struct {
	Transaction TransactionDTO
	Warnings    []Warning
	Skipped     bool
}

type toolResultEntry struct {
	ID           string
	Kind         string // "expense_summary" | "transaction_list" | "balances" | "budget_status" | "unpaid_invoices" | "cash_flow_forecast" | "burn_rate" | "financial_health" | "alerts_summary" | "spending_comparison" | "largest_transactions" | "unusual_spending" | "transaction_created" | "transaction_deleted" | "transaction_updated" | "budget_proposal"
	Summary      *toolExpenseSummary
	Transactions *toolTransactionList
	Balances     []AccountDTO
	BudgetStatus *toolBudgetStatusData
	Invoices     []InvoiceDTO
	Forecast     *CashFlowForecastDTO
	BurnRate     *BurnRateDTO
	Health       *FinancialHealthDTO
	Alerts       *AlertsSummaryDTO
	Comparison   *toolSpendingComparison
	Largest      *LargestTransactionsDTO
	Unusual      *UnusualSpendingDTO
	Created      *toolCreateResult
	Write        *toolWriteResult
	Proposal     *toolBudgetProposalResult
}

type toolTurnContext struct {
	UserID           uuid.UUID
	MessageID        string
	Source           string
	Today            string
	Timezone         string
	PaydayDay        int
	Now              time.Time
	Loc              *time.Location
	CurrentText      string
	RequestText      string
	FollowUp         bool
	WriteIntent      bool
	WriteBlocked     bool
	AdviceRejected   bool
	Observed         map[string]TransactionDTO
	Results          map[string]toolResultEntry
	ExecutedWrites   map[string]toolWriteRecord
	ReadCalls        int
	nextID           int
	categories       []CategoryDTO
	categoriesLoaded bool
	accounts         []AccountDTO
	accountsLoaded   bool
}

func newToolTurnContext(userID uuid.UUID, now time.Time, loc *time.Location, requestText string, categories []CategoryDTO) *toolTurnContext {
	if loc == nil {
		loc = period.Location("")
	}
	ctx := &toolTurnContext{
		UserID:         userID,
		MessageID:      uuid.NewString(),
		Source:         "chat",
		Today:          period.TodayIn(now, loc),
		Timezone:       loc.String(),
		PaydayDay:      1,
		Now:            now,
		Loc:            loc,
		CurrentText:    requestText,
		RequestText:    requestText,
		Observed:       make(map[string]TransactionDTO),
		Results:        make(map[string]toolResultEntry),
		ExecutedWrites: make(map[string]toolWriteRecord),
	}
	if categories != nil {
		ctx.categories = categories
		ctx.categoriesLoaded = true
	}
	return ctx
}

func (t *toolTurnContext) effectivePaydayDay() int {
	if t == nil {
		return 1
	}
	return period.NormalizePayday(t.PaydayDay)
}

func (t *toolTurnContext) record(entry toolResultEntry) string {
	t.nextID++
	id := "res_" + strconv.Itoa(t.nextID)
	entry.ID = id
	t.Results[id] = entry
	return id
}

func (t *toolTurnContext) loadCategories(ctx context.Context, store assistantToolStore) ([]CategoryDTO, error) {
	if t.categoriesLoaded {
		return t.categories, nil
	}
	cats, err := store.ListCategories(ctx)
	if err != nil {
		return nil, err
	}
	t.categories = cats
	t.categoriesLoaded = true
	return cats, nil
}

func (t *toolTurnContext) loadAccounts(ctx context.Context, store assistantToolStore) ([]AccountDTO, error) {
	if t.accountsLoaded {
		return t.accounts, nil
	}
	accs, err := store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	t.accounts = accs
	t.accountsLoaded = true
	return accs, nil
}

func (t *toolTurnContext) setAccounts(accounts []AccountDTO) {
	if accounts != nil {
		t.accounts = accounts
		t.accountsLoaded = true
	}
}

func (t *toolTurnContext) forkForParallelRead(startNextID int) *toolTurnContext {
	return &toolTurnContext{
		UserID:           t.UserID,
		MessageID:        t.MessageID,
		Source:           t.Source,
		Today:            t.Today,
		Timezone:         t.Timezone,
		PaydayDay:        t.PaydayDay,
		Now:              t.Now,
		Loc:              t.Loc,
		CurrentText:      t.CurrentText,
		RequestText:      t.RequestText,
		FollowUp:         t.FollowUp,
		WriteIntent:      t.WriteIntent,
		Observed:         make(map[string]TransactionDTO),
		Results:          make(map[string]toolResultEntry),
		ExecutedWrites:   make(map[string]toolWriteRecord),
		nextID:           startNextID,
		categories:       t.categories,
		categoriesLoaded: t.categoriesLoaded,
		accounts:         t.accounts,
		accountsLoaded:   t.accountsLoaded,
	}
}

func (t *toolTurnContext) mergeParallelRead(sub *toolTurnContext) {
	if sub == nil {
		return
	}
	t.ReadCalls += sub.ReadCalls
	for id, tx := range sub.Observed {
		t.Observed[id] = tx
	}
	for id, res := range sub.Results {
		t.Results[id] = res
	}
	if sub.nextID > t.nextID {
		t.nextID = sub.nextID
	}
}

type toolLoopOutcome struct {
	Reply    string
	Card     Card
	Trace    []string
	Messages []ai.ToolMessage
}

func (s *Service) tryHandleDataQuestionWithTools(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	conversationID pgtype.UUID,
	text string,
	source string,
	wc WriteContext,
) (toolLoopOutcome, bool, error) {
	if s.AI == nil || !s.AI.Available() || isUpcomingSpendingAdvice(text) {
		return toolLoopOutcome{}, false, nil
	}

	readQ := s.poolOr(q)
	var (
		loc        = period.Location("")
		paydayDay  = 1
		categories []CategoryDTO
		accounts   []AccountDTO
		convRows   []generated.AssistantMessage
	)
	_ = s.runParallel(ctx, readQ,
		func(gctx context.Context) error {
			loc, paydayDay = s.periodPrefs(gctx, readQ, userID)
			return nil
		},
		func(gctx context.Context) error {
			var err error
			categories, err = s.ListCategories(gctx, readQ, userID, "")
			if err != nil {
				categories = nil
			}
			return nil
		},
		func(gctx context.Context) error {
			var err error
			accounts, err = s.ListAccounts(gctx, readQ, userID)
			if err != nil {
				accounts = nil
			}
			return nil
		},
		func(gctx context.Context) error {
			if conversationID.Valid {
				rows, err := readQ.ListAssistantMessages(gctx, generated.ListAssistantMessagesParams{
					ConversationID: conversationID,
					UserID:         pgUUIDValue(userID),
				})
				if err == nil {
					convRows = rows
				}
			}
			return nil
		},
	)

	now := s.Now()
	plainHistory, toolHistory, lastTurnUsedReadTool := extractConversationContext(convRows, text)
	merged := requestText(plainHistory, text)
	useLoop, isFollowUp, isWrite := shouldRouteToToolLoopWithPayday(text, merged, lastTurnUsedReadTool, now, loc, paydayDay, categories)
	if !useLoop {
		return toolLoopOutcome{}, false, nil
	}

	timeout := 30 * time.Second
	if s.Cfg != nil && s.Cfg.AITimeout > 0 {
		timeout = s.Cfg.AITimeout
	}
	aiCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tctx := newToolTurnContext(userID, now, loc, merged, categories)
	tctx.PaydayDay = paydayDay
	tctx.setAccounts(accounts)
	if msgID := strings.TrimSpace(wc.RequestID); msgID != "" {
		tctx.MessageID = msgID
	}
	if source == "voice" {
		tctx.Source = "voice"
	}
	tctx.CurrentText = text
	tctx.FollowUp = isFollowUp
	tctx.WriteIntent = isWrite
	store := serviceToolStore{s: s, q: readQ, userID: userID}
	outcome, err := runReadToolLoop(aiCtx, s.AI, store, tctx, toolHistory)
	return outcome, true, err
}

func readToolDefinitions() []ai.ToolDefinition {
	defs := []ai.ToolDefinition{
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "get_expense_summary",
				Description: "Mengambil total dan rincian pengeluaran pada rentang tanggal YYYY-MM-DD (inklusif), opsional disaring per kategori.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"from": map[string]any{
							"type":        "string",
							"description": "Tanggal mulai format YYYY-MM-DD.",
						},
						"to": map[string]any{
							"type":        "string",
							"description": "Tanggal akhir inklusif format YYYY-MM-DD.",
						},
						"category": map[string]any{
							"type":        "string",
							"description": "Nama kategori opsional, misal Makan.",
						},
					},
					"required": []string{"from", "to"},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "list_transactions",
				Description: "Mengambil daftar transaksi nyata, opsional disaring rentang tanggal YYYY-MM-DD, kategori, kata kunci deskripsi, dan batas baris.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"from": map[string]any{
							"type":        "string",
							"description": "Tanggal mulai opsional format YYYY-MM-DD (wajib bila user menyebut periode).",
						},
						"to": map[string]any{
							"type":        "string",
							"description": "Tanggal akhir inklusif opsional format YYYY-MM-DD.",
						},
						"category": map[string]any{
							"type":        "string",
							"description": "Nama kategori opsional.",
						},
						"query": map[string]any{
							"type":        "string",
							"description": "Kata kunci deskripsi opsional, misal fossil atau kopi.",
						},
						"limit": map[string]any{
							"type":        "integer",
							"description": "Jumlah maksimum baris (1 sampai 50, default 20).",
						},
					},
					"required": []string{},
				},
			},
		},
	}
	defs = append(defs, domainReadToolDefinitions()...)
	return append(defs,
		ai.ToolDefinition{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "create_transaction",
				Description: "Mencatat satu transaksi baru (expense, income, atau transfer) saat user melaporkan transaksi aktual.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type": map[string]any{
							"type":        "string",
							"enum":        []string{"expense", "income", "transfer"},
							"description": "Tipe transaksi: expense, income, atau transfer.",
						},
						"amount": map[string]any{
							"type":        "integer",
							"description": "Nominal rupiah bulat lebih dari 0.",
						},
						"description": map[string]any{
							"type":        "string",
							"description": "Objek atau deskripsi transaksi spesifik (bukan kata kerja kosong).",
						},
						"category": map[string]any{
							"type":        "string",
							"description": "Nama kategori pengguna opsional untuk expense/income.",
						},
						"account": map[string]any{
							"type":        "string",
							"description": "Nama akun opsional untuk expense/income.",
						},
						"fromAccount": map[string]any{
							"type":        "string",
							"description": "Nama akun asal untuk transfer.",
						},
						"toAccount": map[string]any{
							"type":        "string",
							"description": "Nama akun tujuan untuk transfer.",
						},
						"date": map[string]any{
							"type":        "string",
							"description": "Tanggal transaksi opsional format YYYY-MM-DD sesuai pesan user.",
						},
					},
					"required": []string{"type", "amount", "description"},
				},
			},
		},
		ai.ToolDefinition{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "delete_transaction",
				Description: "Membatalkan/menghapus satu transaksi nyata yang ID-nya sudah dibaca lewat list_transactions pada giliran ini.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{
							"type":        "string",
							"description": "ID transaksi hasil list_transactions giliran ini.",
						},
						"reason": map[string]any{
							"type":        "string",
							"description": "Alasan singkat penghapusan.",
						},
					},
					"required": []string{"id"},
				},
			},
		},
		ai.ToolDefinition{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "update_transaction",
				Description: "Mengubah nominal, deskripsi, atau kategori transaksi nyata yang ID-nya sudah dibaca lewat list_transactions pada giliran ini.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{
							"type":        "string",
							"description": "ID transaksi hasil list_transactions giliran ini.",
						},
						"amount": map[string]any{
							"type":        "integer",
							"description": "Nominal rupiah baru opsional (integer > 0).",
						},
						"description": map[string]any{
							"type":        "string",
							"description": "Deskripsi baru opsional.",
						},
						"category": map[string]any{
							"type":        "string",
							"description": "Nama kategori baru opsional.",
						},
					},
					"required": []string{"id"},
				},
			},
		},
		budgetProposalToolDefinition(),
		ai.ToolDefinition{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "finish",
				Description: "Akhiri giliran dan pilih resultIds hasil tool giliran ini untuk ditampilkan, isi advice untuk saran/konsultasi terverifikasi, atau isi askUser untuk klarifikasi.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"resultIds": map[string]any{
							"type":        "array",
							"items":       map[string]any{"type": "string"},
							"description": "Daftar resultId yang diperoleh dari tool pada giliran ini.",
						},
						"note": map[string]any{
							"type":        "string",
							"description": "Kalimat pengantar singkat tanpa angka, nominal rupiah, atau tanggal.",
						},
						"advice": map[string]any{
							"type":        "string",
							"description": "Jawaban konsultasi, analisis, saran keuangan, konsep umum, atau penolakan fitur tidak tersedia (mis. mutasi bank). Semua nominal rupiah di advice WAJIB berasal dari hasil tool giliran ini atau teks user.",
						},
						"askUser": map[string]any{
							"type":        "string",
							"description": "Satu pertanyaan klarifikasi singkat bila tanggal atau kategori tidak jelas.",
						},
					},
					"required": []string{"resultIds", "note"},
				},
			},
		},
	)
}

func readToolSystemPrompt(today, tz string, paydayDay int, now time.Time, loc *time.Location, categories []CategoryDTO, accounts []AccountDTO) string {
	catNames := make([]string, 0, len(categories))
	for _, c := range categories {
		if name := strings.TrimSpace(c.Name); name != "" {
			catNames = append(catNames, name)
		}
	}
	catLine := "-"
	if len(catNames) > 0 {
		catLine = strings.Join(catNames, ", ")
	}
	accNames := make([]string, 0, len(accounts))
	for _, a := range accounts {
		if name := strings.TrimSpace(a.Name); name != "" {
			accNames = append(accNames, name)
		}
	}
	accLine := "-"
	if len(accNames) > 0 {
		accLine = strings.Join(accNames, ", ")
	}
	cycleLine := ""
	if normPayday := period.NormalizePayday(paydayDay); normPayday > 1 && !now.IsZero() {
		if loc == nil {
			loc = period.Location(tz)
		}
		curr := period.CurrentCycle(loc, now, normPayday)
		prev := period.ShiftCycle(curr, -1, loc, normPayday)
		cycleLine = fmt.Sprintf(
			"\nSiklus gajian pengguna dimulai tanggal %d: siklus ini = %s s/d %s, siklus lalu = %s s/d %s. Gunakan rentang siklus ini saat user menyebut \"siklus ini\" atau \"bulan ini\", dan siklus lalu saat menyebut \"siklus lalu\" atau \"bulan lalu\".",
			normPayday,
			curr.StartDate.In(loc).Format("2006-01-02"),
			curr.EndDate.In(loc).AddDate(0, 0, -1).Format("2006-01-02"),
			prev.StartDate.In(loc).Format("2006-01-02"),
			prev.EndDate.In(loc).AddDate(0, 0, -1).Format("2006-01-02"),
		)
	}
	return fmt.Sprintf(`Kamu asisten keuangan Fisca. Hari ini: %s (%s).%s

Aturan:
- Untuk pertanyaan tentang data, SELALU panggil tool baca dulu.
- Pilih tool baca sesuai domain: get_balances (saldo akun), get_budget_status (status/sisa budget), list_unpaid_invoices (invoice/tagihan belum lunas), get_cash_flow_forecast (proyeksi cash flow), get_burn_rate (burn rate harian, batas aman belanja harian, dan estimasi saldo akhir siklus/cukup sampai gajian), get_financial_health (kesehatan keuangan, dana darurat/runway, rasio utang/DTI, rasio tabungan), get_alerts (peringatan/alert cashflow, pengingat catat harian, tagihan & langganan jatuh tempo), compare_spending (kenapa pengeluaran naik/turun atau perbandingan periode), get_largest_transactions (transaksi terbesar), get_unusual_spending (pengeluaran tidak biasa), list_transactions (daftar/cari transaksi), atau get_expense_summary (ringkasan/total pengeluaran).
- Panggil hanya tool baca yang benar-benar relevan dengan pertanyaan user (umumnya 1 sampai 3 tool); jangan memanggil semua tool baca sekaligus bila tidak dibutuhkan.
- Gunakan rentang tanggal persis seperti yang diminta user. Jika tool menolak rentang, panggil ulang segera dengan rentang dari alasan penolakan.
- Gunakan create_transaction HANYA bila user melaporkan atau memerintahkan pencatatan transaksi aktual (bukan pertanyaan, pengandaian, atau larangan).
- Bila deskripsi terlalu umum (mis. hanya "bayar 50rb") atau nominal belum jelas, JANGAN panggil create_transaction; tanyakan lewat finish.askUser.
- Untuk kalimat berisi beberapa transaksi, panggil create_transaction satu kali per transaksi lalu masukkan semua resultId ke finish.resultIds.
- Untuk menghapus atau mengubah transaksi, SELALU panggil list_transactions dulu pada giliran ini untuk mendapatkan id transaksi nyata.
- Jika lebih dari satu kandidat transaksi cocok dan tidak jelas mana yang dimaksud, JANGAN hapus atau ubah; tanyakan pilihan pastinya lewat finish.askUser.
- Jika user meminta mengganti nominal atau deskripsi transaksi yang sudah ada (termasuk kalimat seperti "hapus X dan rubah menjadi Y"), gunakan update_transaction, bukan delete_transaction.
- Jika user melarang atau membatalkan aksi tulis ("jangan catat", "jangan hapus", "batal"), JANGAN panggil tool tulis; jelaskan di finish.note bahwa tidak ada data yang diubah.
- Untuk usulan perubahan anggaran/budget, gunakan create_budget_proposal (perubahan baru berlaku setelah disetujui user; jangan pernah menyatakan budget sudah berubah; bila user melarang atau membatalkan, jangan panggil tool).
- Untuk konsultasi, analisis, atau saran berbasis data keuangan user, panggil tool baca yang relevan dulu lalu tulis analisis di finish.advice hanya memakai angka dari hasil tool atau teks user.
- Untuk pertanyaan konsep keuangan umum, fitur yang belum tersedia (mis. impor/pencocokan mutasi bank), atau di luar keuangan pribadi, jawab singkat dan sopan di finish.advice tanpa memanggil tool dan tanpa mengarang nominal.
- Jika tanggal atau kategori tidak jelas atau ambigu, isi finish.askUser dengan satu pertanyaan singkat.
- Akhiri SELALU dengan finish. resultIds hanya dari hasil tool giliran ini.
- Di finish.note jangan tulis angka, nominal, atau tanggal. Program yang menampilkannya.
- Pertanyaan lanjutan mewarisi filter dari giliran sebelumnya kecuali user mengganti.

Kategori pengguna: %s
Akun pengguna: %s`, today, tz, cycleLine, catLine, accLine)
}

func buildToolLoopMessages(tctx *toolTurnContext, history []ai.ToolMessage, cats []CategoryDTO, accs []AccountDTO) []ai.ToolMessage {
	messages := make([]ai.ToolMessage, 0, len(history)+2)
	messages = append(messages, ai.ToolMessage{
		Role:    "system",
		Content: readToolSystemPrompt(tctx.Today, tctx.Timezone, tctx.effectivePaydayDay(), tctx.Now, tctx.Loc, cats, accs),
	})
	messages = append(messages, history...)
	userContent := strings.TrimSpace(tctx.CurrentText)
	if userContent == "" {
		userContent = tctx.RequestText
	}
	return append(messages, ai.ToolMessage{
		Role:    "user",
		Content: userContent,
	})
}

func encodePersistedToolTurn(trace []string, messages []ai.ToolMessage) ([]byte, error) {
	return json.Marshal(persistedToolTurn{
		Trace:    trace,
		Messages: compactToolMessagesForHistory(messages),
	})
}

func decodePersistedToolTurn(raw []byte) persistedToolTurn {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return persistedToolTurn{}
	}
	if strings.HasPrefix(trimmed, "[") {
		var trace []string
		if err := json.Unmarshal([]byte(trimmed), &trace); err == nil {
			return persistedToolTurn{Trace: trace}
		}
		return persistedToolTurn{}
	}
	var out persistedToolTurn
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return persistedToolTurn{}
	}
	return out
}

func compactToolMessagesForHistory(msgs []ai.ToolMessage) []ai.ToolMessage {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]ai.ToolMessage, 0, len(msgs))
	for _, m := range msgs {
		copied := ai.ToolMessage{
			Role:       m.Role,
			Content:    m.Content,
			ToolCallID: m.ToolCallID,
		}
		if len(m.ToolCalls) > 0 {
			copied.ToolCalls = make([]ai.ToolCall, len(m.ToolCalls))
			for i, tc := range m.ToolCalls {
				if len(tc.ExtraContent) > 0 {
					tc.ExtraContent = append(json.RawMessage(nil), tc.ExtraContent...)
				}
				copied.ToolCalls[i] = tc
			}
		}
		if copied.Role == "tool" {
			copied.Content = compactToolResultJSON(copied.Content)
		} else {
			copied.Content = capRunes(copied.Content, 400)
		}
		out = append(out, copied)
	}
	return out
}

func compactToolResultJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return capRunes(trimmed, maxPersistedToolContentRunes)
	}
	if items, ok := obj["items"].([]any); ok && len(items) > maxPersistedToolTxItems {
		obj["items"] = items[:maxPersistedToolTxItems]
		obj["truncated"] = true
	}
	encoded, err := json.Marshal(obj)
	if err == nil && len([]rune(string(encoded))) <= maxPersistedToolContentRunes {
		return string(encoded)
	}
	minimal := make(map[string]any)
	for _, key := range []string{"ok", "resultId", "period", "from", "to", "category", "count", "reason", "hasData"} {
		if val, exists := obj[key]; exists {
			minimal[key] = val
		}
	}
	minimal["truncated"] = true
	b, err := json.Marshal(minimal)
	if err != nil {
		return capRunes(trimmed, maxPersistedToolContentRunes)
	}
	return string(b)
}

func validToolMessageSequence(msgs []ai.ToolMessage) bool {
	pending := make(map[string]struct{})
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			if len(pending) > 0 {
				return false
			}
			for _, tc := range m.ToolCalls {
				if strings.TrimSpace(tc.ID) == "" {
					return false
				}
				if _, dup := pending[tc.ID]; dup {
					return false
				}
				pending[tc.ID] = struct{}{}
			}
		case "tool":
			if strings.TrimSpace(m.ToolCallID) == "" {
				return false
			}
			if _, ok := pending[m.ToolCallID]; !ok {
				return false
			}
			delete(pending, m.ToolCallID)
		case "user", "system":
			if len(pending) > 0 {
				return false
			}
		default:
			return false
		}
	}
	return len(pending) == 0
}

// requestText merges up to two preceding user prompts when each assistant reply
// ended with a question mark, so clarification answers keep their prior context.
func requestText(history []plainHistoryMessage, current string) string {
	parts := []string{current}
	for i := len(history) - 1; i >= 1 && len(parts) < 3; i -= 2 {
		assistant, user := history[i], history[i-1]
		if assistant.Role != "assistant" || !strings.HasSuffix(strings.TrimSpace(assistant.Text), "?") {
			break
		}
		if user.Role != "user" {
			break
		}
		parts = append([]string{user.Text}, parts...)
	}
	return strings.Join(parts, "\n")
}

type convToolTurn struct {
	msgs         []ai.ToolMessage
	usedReadTool bool
}

func extractConversationContext(rows []generated.AssistantMessage, current string) ([]plainHistoryMessage, []ai.ToolMessage, bool) {
	if len(rows) == 0 {
		return nil, nil, false
	}
	if last := rows[len(rows)-1]; last.Role == "user" && last.Content != nil &&
		strings.TrimSpace(*last.Content) == strings.TrimSpace(current) {
		rows = rows[:len(rows)-1]
	}
	if len(rows) == 0 {
		return nil, nil, false
	}

	plain := make([]plainHistoryMessage, 0, len(rows))
	turns := make([]convToolTurn, 0, len(rows)/2+1)
	pendingUserIdx := -1

	for _, row := range rows {
		if row.Role == "tool" {
			continue
		}
		text := ""
		if row.Content != nil {
			text = strings.TrimSpace(*row.Content)
		}
		if text != "" && (row.Role == "user" || row.Role == "assistant") {
			plain = append(plain, plainHistoryMessage{Role: row.Role, Text: text})
		}

		switch row.Role {
		case "user":
			if text == "" {
				continue
			}
			turns = append(turns, convToolTurn{
				msgs: []ai.ToolMessage{{Role: "user", Content: capRunes(text, 400)}},
			})
			pendingUserIdx = len(turns) - 1
		case "assistant":
			persisted := decodePersistedToolTurn(row.ToolCalls)
			usedReadTool := hasReadToolTrace(persisted.Trace) || len(persisted.Messages) > 0

			var turnMsgs []ai.ToolMessage
			if len(persisted.Messages) > 0 && validToolMessageSequence(persisted.Messages) {
				turnMsgs = append(turnMsgs, compactToolMessagesForHistory(persisted.Messages)...)
			}
			if text != "" {
				turnMsgs = append(turnMsgs, ai.ToolMessage{Role: "assistant", Content: capRunes(text, 400)})
			}
			if len(turnMsgs) == 0 {
				pendingUserIdx = -1
				continue
			}
			if pendingUserIdx >= 0 {
				turns[pendingUserIdx].msgs = append(turns[pendingUserIdx].msgs, turnMsgs...)
				turns[pendingUserIdx].usedReadTool = usedReadTool
				pendingUserIdx = -1
			} else {
				turns = append(turns, convToolTurn{
					msgs:         turnMsgs,
					usedReadTool: usedReadTool,
				})
			}
		}
	}

	if len(turns) == 0 {
		return plain, nil, false
	}
	lastTurnUsedReadTool := turns[len(turns)-1].usedReadTool

	// Select recent whole turns so tool_call / tool message pairs are never split.
	startTurn := len(turns)
	totalMsgs := 0
	for i := len(turns) - 1; i >= 0; i-- {
		n := len(turns[i].msgs)
		if startTurn < len(turns) && totalMsgs+n > maxToolHistoryMessages {
			break
		}
		totalMsgs += n
		startTurn = i
	}

	toolHistory := make([]ai.ToolMessage, 0, totalMsgs)
	for _, turn := range turns[startTurn:] {
		toolHistory = append(toolHistory, turn.msgs...)
	}
	return plain, toolHistory, lastTurnUsedReadTool
}

func hasReadToolTrace(trace []string) bool {
	for _, entry := range trace {
		if entry == "tool_loop" || strings.HasPrefix(entry, "tool:") {
			return true
		}
	}
	return false
}

type summaryToolArgs struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Category string `json:"category"`
}

type createTxToolArgs struct {
	Type        string `json:"type"`
	Amount      int64  `json:"amount"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Account     string `json:"account"`
	FromAccount string `json:"fromAccount"`
	ToAccount   string `json:"toAccount"`
	Date        string `json:"date"`
}

type listTxToolArgs struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Category string `json:"category"`
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
}

type deleteTxToolArgs struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type updateTxToolArgs struct {
	ID          string  `json:"id"`
	Amount      *int64  `json:"amount"`
	Description *string `json:"description"`
	Category    string  `json:"category"`
}

type finishToolArgs struct {
	ResultIDs []string `json:"resultIds"`
	Note      string   `json:"note"`
	Advice    string   `json:"advice"`
	AskUser   string   `json:"askUser"`
}

func runReadToolLoop(
	ctx context.Context,
	caller toolCaller,
	store assistantToolStore,
	tctx *toolTurnContext,
	history []ai.ToolMessage,
) (toolLoopOutcome, error) {
	if caller == nil || !caller.Available() {
		return toolLoopOutcome{}, ai.ErrUnavailable
	}
	cats, _ := tctx.loadCategories(ctx, store)
	accs, _ := tctx.loadAccounts(ctx, store)
	messages := buildToolLoopMessages(tctx, history, cats, accs)
	turnStartIdx := len(messages)
	tools := readToolDefinitions()
	trace := []string{"tool_loop"}

	var (
		finished     bool
		finalFinish  finishToolArgs
		guardRetries int
	)

	for step := 0; step < maxReadToolSteps && !finished; step++ {
		resp, err := caller.ChatWithTools(ctx, ai.ToolChatRequest{
			Messages:   messages,
			Tools:      tools,
			ToolChoice: "required",
		})
		if err != nil {
			return toolLoopOutcome{}, err
		}

		messages = append(messages, resp.Message)
		if len(resp.ToolCalls) == 0 {
			if guardRetries < maxReadGuardRetries {
				guardRetries++
				trace = append(trace, "guard:no_tool_retry")
				messages = append(messages, ai.ToolMessage{
					Role:    "user",
					Content: "Panggil tool baca dulu sebelum menjawab, lalu akhiri dengan finish.",
				})
				continue
			}
			break
		}

		preValidated, preReject, batchErr := prevalidateCreateBatch(ctx, store, tctx, resp.ToolCalls)
		if batchErr != nil {
			return toolLoopOutcome{}, batchErr
		}
		batchCreateRejected := len(preReject) > 0

		var prefetched []parallelReadResult
		if canRunConcurrentReadTools(store) {
			var err error
			prefetched, err = runParallelReadToolPrefix(ctx, store, tctx, resp.ToolCalls)
			if err != nil {
				return toolLoopOutcome{}, err
			}
		}

		// Queue any follow-up user reminder until every tool_call_id has a matching
		// tool role message so the OpenAI conversation sequence remains valid.
		var pendingUserReminder string

		for i, tc := range resp.ToolCalls {
			if i < len(prefetched) {
				trace, messages = recordReadToolCall(trace, messages, tc.ID, tc.Function.Name, prefetched[i].content, prefetched[i].rejected)
				continue
			}
			if content, rejected, handled, execErr := dispatchReadTool(ctx, store, tctx, tc); handled {
				if execErr != nil {
					return toolLoopOutcome{}, execErr
				}
				trace, messages = recordReadToolCall(trace, messages, tc.ID, tc.Function.Name, content, rejected)
				continue
			}

			switch tc.Function.Name {
			case "create_transaction":
				var (
					content string
					trTag   string
					execErr error
				)
				if preValidated != nil {
					if batchCreateRejected {
						reason := preReject[tc.ID]
						if reason == "" {
							reason = "Dibatalkan sementara karena ada transaksi lain dalam pesan yang belum valid."
						}
						content = mustJSON(map[string]any{"done": false, "reason": reason})
						trTag = "tool:create_transaction:blocked"
					} else {
						content, trTag, execErr = commitCreateTransaction(ctx, store, tctx, preValidated[tc.ID])
					}
				} else {
					content, trTag, execErr = executeCreateTransaction(ctx, store, tctx, tc.Function.Arguments)
				}
				if execErr != nil {
					return toolLoopOutcome{}, execErr
				}
				trace = append(trace, trTag)
				messages = append(messages, ai.ToolMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    content,
				})
			case "delete_transaction":
				content, trTag, execErr := executeDeleteTransaction(ctx, store, tctx, tc.Function.Arguments)
				if execErr != nil {
					return toolLoopOutcome{}, execErr
				}
				trace = append(trace, trTag)
				messages = append(messages, ai.ToolMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    content,
				})
			case "update_transaction":
				content, trTag, execErr := executeUpdateTransaction(ctx, store, tctx, tc.Function.Arguments)
				if execErr != nil {
					return toolLoopOutcome{}, execErr
				}
				trace = append(trace, trTag)
				messages = append(messages, ai.ToolMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    content,
				})
			case "create_budget_proposal":
				content, trTag, execErr := executeCreateBudgetProposal(ctx, store, tctx, tc.Function.Arguments)
				if execErr != nil {
					return toolLoopOutcome{}, execErr
				}
				trace = append(trace, trTag)
				messages = append(messages, ai.ToolMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    content,
				})
			case "finish":
				var args finishToolArgs
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
					trace = append(trace, "tool:finish:invalid_json")
					messages = append(messages, ai.ToolMessage{
						Role:       "tool",
						ToolCallID: tc.ID,
						Content:    mustJSON(map[string]any{"ok": false, "reason": "Argumen finish tidak valid."}),
					})
					continue
				}
				if shouldRequireReadRetry(tctx, args, guardRetries) {
					guardRetries++
					trace = append(trace, "guard:require_read_retry")
					messages = append(messages, ai.ToolMessage{
						Role:       "tool",
						ToolCallID: tc.ID,
						Content:    mustJSON(map[string]any{"ok": false, "reason": "Panggil tool baca dulu sebelum menjawab."}),
					})
					pendingUserReminder = "Panggil tool baca dulu sebelum menjawab."
					continue
				}
				if advice := strings.TrimSpace(args.Advice); advice != "" {
					grounding := toolTurnGroundingContext(tctx, history)
					if hasUngroundedRupiah(advice, grounding) {
						if guardRetries < maxReadGuardRetries {
							guardRetries++
							trace = append(trace, "guard:ungrounded_advice_retry")
							messages = append(messages, ai.ToolMessage{
								Role:       "tool",
								ToolCallID: tc.ID,
								Content:    mustJSON(map[string]any{"ok": false, "reason": "Teks advice menyebut nominal rupiah yang tidak berasal dari hasil tool. Panggil tool baca dulu atau hapus angka yang tidak terverifikasi."}),
							})
							pendingUserReminder = "Jangan mengarang nominal rupiah. Gunakan hanya angka dari hasil tool."
							continue
						}
						tctx.AdviceRejected = true
					}
				}
				finalFinish = args
				finished = true
				trace = append(trace, "tool:finish")
				messages = append(messages, ai.ToolMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    mustJSON(map[string]any{"ok": true}),
				})
			default:
				trace = append(trace, "tool:unknown:"+tc.Function.Name)
				messages = append(messages, ai.ToolMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    mustJSON(map[string]any{"ok": false, "reason": "Tool tidak dikenal."}),
				})
			}
		}

		if !finished && pendingUserReminder != "" {
			messages = append(messages, ai.ToolMessage{
				Role:    "user",
				Content: pendingUserReminder,
			})
		}
	}

	reply, card := finalizeToolOutcome(tctx, finalFinish, toolTurnGroundingContext(tctx, history))
	var persistedMsgs []ai.ToolMessage
	if finished && validToolMessageSequence(messages[turnStartIdx:]) {
		persistedMsgs = compactToolMessagesForHistory(messages[turnStartIdx:])
	}
	return toolLoopOutcome{
		Reply:    reply,
		Card:     card,
		Trace:    trace,
		Messages: persistedMsgs,
	}, nil
}

func dateCheckSourceText(tctx *toolTurnContext) string {
	current := strings.TrimSpace(tctx.CurrentText)
	if current != "" {
		if period.ParseDatePhraseWithPayday(current, tctx.Now, tctx.Loc, tctx.effectivePaydayDay()).Status == period.PhraseMatched ||
			explicitISODateRe.MatchString(current) {
			return current
		}
	}
	return tctx.RequestText
}

func shouldRequireReadRetry(tctx *toolTurnContext, args finishToolArgs, guardRetries int) bool {
	if guardRetries >= maxReadGuardRetries || tctx.ReadCalls > 0 || len(tctx.ExecutedWrites) > 0 || len(tctx.Results) > 0 {
		return false
	}
	if isNegatedWriteTurn(tctx) {
		return false
	}
	if !tctx.WriteIntent && !tctx.FollowUp && !looksLikeDataQuestion(tctx.RequestText) {
		return false
	}
	if strings.TrimSpace(args.AskUser) != "" {
		if tctx.WriteIntent && !isWriteToolRequest(tctx.RequestText) {
			return false
		}
		phrase := period.ParseDatePhraseWithPayday(dateCheckSourceText(tctx), tctx.Now, tctx.Loc, tctx.effectivePaydayDay())
		if phrase.Status != period.PhraseMatched {
			return false
		}
	}
	return true
}

func isNegatedWriteTurn(tctx *toolTurnContext) bool {
	if (negatedWriteCommand(tctx.CurrentText, deleteVerbRe) || negatedWriteCommand(tctx.RequestText, deleteVerbRe)) &&
		!userAskedWrite(tctx, deleteVerbRe) {
		return true
	}
	if (negatedWriteCommand(tctx.CurrentText, updateVerbRe) || negatedWriteCommand(tctx.RequestText, updateVerbRe)) &&
		!userAskedWrite(tctx, updateVerbRe) {
		return true
	}
	if (negatedWriteCommand(tctx.CurrentText, createVerbRe) || negatedWriteCommand(tctx.RequestText, createVerbRe)) &&
		!userAskedWrite(tctx, createVerbRe) {
		return true
	}
	if (negatedWriteCommand(tctx.CurrentText, budgetProposalVerbRe) ||
		negatedWriteCommand(tctx.RequestText, budgetProposalVerbRe) ||
		negatedWriteCommand(tctx.CurrentText, budgetNegateTargetRe) ||
		negatedWriteCommand(tctx.RequestText, budgetNegateTargetRe)) &&
		!userAskedBudgetProposal(tctx) {
		return true
	}
	return false
}

func resolveOptionalToolCategory(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	categoryName string,
	expenseOnly bool,
) (*CategoryDTO, string, error) {
	trimmedCat := strings.TrimSpace(categoryName)
	if trimmedCat == "" {
		return nil, "", nil
	}
	cats, catErr := tctx.loadCategories(ctx, store)
	if catErr != nil {
		return nil, "", catErr
	}
	cat, ok, reason := resolveToolCategory(cats, trimmedCat, expenseOnly)
	if !ok {
		return nil, reason, nil
	}
	return &cat, "", nil
}

func prepareReadToolQuery(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	from, to, categoryName string,
	expenseOnly bool,
) (period.DateRange, period.Range, *CategoryDTO, string, error) {
	tctx.ReadCalls++
	paydayDay := tctx.effectivePaydayDay()

	dr := period.DateRange{
		From: strings.TrimSpace(from),
		To:   strings.TrimSpace(to),
	}
	if ok, reason := period.CheckDateRangeWithPayday(dr, dateCheckSourceText(tctx), tctx.Now, tctx.Loc, paydayDay); !ok {
		return period.DateRange{}, period.Range{}, nil, reason, nil
	}

	r, err := period.ParseWithPayday(dr.PeriodKey(), tctx.Loc, tctx.Now, paydayDay)
	if err != nil {
		return period.DateRange{}, period.Range{}, nil, "Rentang tanggal tidak valid.", nil
	}

	resolvedCat, reason, catErr := resolveOptionalToolCategory(ctx, store, tctx, categoryName, expenseOnly)
	if catErr != nil || reason != "" {
		return period.DateRange{}, period.Range{}, nil, reason, catErr
	}
	return dr, r, resolvedCat, "", nil
}

func resolveToolCategory(categories []CategoryDTO, requested string, expenseOnly bool) (CategoryDTO, bool, string) {
	if cat, matched, ambiguous := matchCategoryByNormalizedName(categories, "expense", requested); matched {
		return cat, true, ""
	} else if ambiguous {
		return CategoryDTO{}, false, fmt.Sprintf("Kategori %q cocok dengan lebih dari satu kategori.", requested)
	}
	if cat, matched := matchBudgetProposalCategory(categories, requested); matched {
		return cat, true, ""
	}
	if !expenseOnly {
		if cat, matched, ambiguous := matchCategoryByNormalizedName(categories, "income", requested); matched {
			return cat, true, ""
		} else if ambiguous {
			return CategoryDTO{}, false, fmt.Sprintf("Kategori %q cocok dengan lebih dari satu kategori.", requested)
		}
	}

	names := make([]string, 0, len(categories))
	for _, c := range categories {
		if expenseOnly && c.Kind != "expense" {
			continue
		}
		if name := strings.TrimSpace(c.Name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return CategoryDTO{}, false, fmt.Sprintf("Kategori %q tidak ditemukan.", requested)
	}
	return CategoryDTO{}, false, fmt.Sprintf("Kategori %q tidak ditemukan. Kategori yang tersedia: %s.", requested, strings.Join(names, ", "))
}

func executeGetExpenseSummary(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, bool, error) {
	var args summaryToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"ok": false, "reason": "Argumen JSON tidak valid."}), true, nil
	}

	dr, r, cat, rejectReason, err := prepareReadToolQuery(ctx, store, tctx, args.From, args.To, args.Category, true)
	if err != nil {
		return "", false, err
	}
	if rejectReason != "" {
		return mustJSON(map[string]any{"ok": false, "reason": rejectReason}), true, nil
	}

	sum, err := store.ExpenseSummary(ctx, r, dr, cat)
	if err != nil {
		return "", false, err
	}

	resID := tctx.record(toolResultEntry{
		Kind:    "expense_summary",
		Summary: &sum,
	})
	return mustJSON(map[string]any{
		"ok":       true,
		"resultId": resID,
		"period":   sum.Period.Label,
		"from":     dr.From,
		"to":       dr.To,
		"category": sum.FilteredCategory,
		"hasData":  sum.Summary.Expense > 0 || sum.Summary.Income > 0 || sum.FilteredTotal > 0,
	}), false, nil
}

func executeListTransactions(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, bool, error) {
	var args listTxToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"ok": false, "reason": "Argumen JSON tidak valid."}), true, nil
	}

	var (
		drPtr *period.DateRange
		rPtr  *period.Range
		cat   *CategoryDTO
	)
	if strings.TrimSpace(args.From) == "" && strings.TrimSpace(args.To) == "" {
		tctx.ReadCalls++
		phrase := period.ParseDatePhrase(dateCheckSourceText(tctx), tctx.Now, tctx.Loc)
		if phrase.Status == period.PhraseMatched {
			reason := fmt.Sprintf("Rentang salah. Teks user berarti %s s/d %s. Panggil ulang dengan rentang itu.", phrase.Range.From, phrase.Range.To)
			return mustJSON(map[string]any{"ok": false, "reason": reason}), true, nil
		}
		if phrase.Status == period.PhraseAmbiguous {
			return mustJSON(map[string]any{"ok": false, "reason": "Frasa tanggal ambigu. Tanyakan tanggal pastinya ke user."}), true, nil
		}
		resolvedCat, reason, catErr := resolveOptionalToolCategory(ctx, store, tctx, args.Category, false)
		if catErr != nil {
			return "", false, catErr
		}
		if reason != "" {
			return mustJSON(map[string]any{"ok": false, "reason": reason}), true, nil
		}
		cat = resolvedCat
	} else {
		dr, r, resolvedCat, rejectReason, err := prepareReadToolQuery(ctx, store, tctx, args.From, args.To, args.Category, false)
		if err != nil {
			return "", false, err
		}
		if rejectReason != "" {
			return mustJSON(map[string]any{"ok": false, "reason": rejectReason}), true, nil
		}
		drPtr = &dr
		rPtr = &r
		cat = resolvedCat
	}

	limit := args.Limit
	if limit <= 0 {
		limit = defaultToolTxLimit
	}
	if limit > maxToolTxLimit {
		limit = maxToolTxLimit
	}

	items, err := store.ListTransactions(ctx, rPtr, drPtr, cat, strings.TrimSpace(args.Query), limit)
	if err != nil {
		return "", false, err
	}

	for _, item := range items {
		tctx.Observed[item.ID] = item
	}

	catName := ""
	if cat != nil {
		catName = cat.Name
	}
	pDTO := PeriodDTO{Label: "semua periode"}
	if rPtr != nil {
		pDTO = periodDTO(*rPtr)
	}
	fromStr, toStr := "", ""
	if drPtr != nil {
		fromStr = drPtr.From
		toStr = drPtr.To
	}

	resID := tctx.record(toolResultEntry{
		Kind: "transaction_list",
		Transactions: &toolTransactionList{
			Period:   pDTO,
			Category: catName,
			Items:    items,
		},
	})

	compactCount := min(maxModelContextTxRows, len(items))
	compact := make([]map[string]any, 0, compactCount)
	for _, item := range items[:compactCount] {
		row := map[string]any{
			"id":          item.ID,
			"date":        shortISODate(item.OccurredAt),
			"description": item.Description,
			"type":        item.Type,
			"amount":      item.Amount,
		}
		if item.CategoryName != nil && *item.CategoryName != "" {
			row["category"] = *item.CategoryName
		}
		compact = append(compact, row)
	}

	return mustJSON(map[string]any{
		"ok":       true,
		"resultId": resID,
		"period":   pDTO.Label,
		"from":     fromStr,
		"to":       toStr,
		"category": catName,
		"count":    len(items),
		"items":    compact,
	}), false, nil
}

func clauseWords(clause string) []string {
	return strings.FieldsFunc(clause, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func asked(text string, verb *regexp.Regexp) bool {
	for _, clause := range clauseSplitRe.Split(strings.ToLower(text), -1) {
		words := clauseWords(clause)
		for i, w := range words {
			if !verb.MatchString(w) {
				continue
			}
			before := words[max(0, i-3):i]
			negated := false
			for _, bw := range before {
				if writeNegationRe.MatchString(bw) {
					negated = true
					break
				}
			}
			if !negated {
				return true
			}
		}
	}
	return false
}

func negatedWriteCommand(text string, verb *regexp.Regexp) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	if containsAny(lower, "tidak jadi", "gak jadi", "nggak jadi", "ga jadi", "enggak jadi") {
		return true
	}
	words := clauseWords(lower)
	if len(words) <= 2 && len(words) > 0 {
		for _, w := range words {
			if w == "jangan" || w == "batal" {
				return true
			}
		}
	}
	for _, clause := range clauseSplitRe.Split(lower, -1) {
		cWords := clauseWords(clause)
		for i, w := range cWords {
			if !verb.MatchString(w) {
				continue
			}
			before := cWords[max(0, i-3):i]
			for _, bw := range before {
				if writeNegationRe.MatchString(bw) {
					return true
				}
			}
		}
	}
	return false
}

func userAskedWrite(tctx *toolTurnContext, verb *regexp.Regexp) bool {
	if negatedWriteCommand(tctx.CurrentText, verb) {
		return false
	}
	return asked(tctx.RequestText, verb)
}

func executeDeleteTransaction(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, string, error) {
	var args deleteTxToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"done": false, "reason": "Argumen JSON tidak valid."}), "tool:delete_transaction:blocked", nil
	}
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return mustJSON(map[string]any{"done": false, "reason": "ID transaksi wajib diisi."}), "tool:delete_transaction:blocked", nil
	}

	observedTx, ok := tctx.Observed[id]
	if !ok {
		return mustJSON(map[string]any{
			"done":   false,
			"reason": "ID transaksi belum pernah dibaca pada giliran ini. Panggil list_transactions dulu.",
		}), "tool:delete_transaction:blocked", nil
	}
	if !userAskedWrite(tctx, deleteVerbRe) {
		tctx.WriteBlocked = true
		return mustJSON(map[string]any{
			"done":   false,
			"reason": "User tidak meminta penghapusan atau membatalkan perintah hapus.",
		}), "tool:delete_transaction:blocked", nil
	}

	requestID := fmt.Sprintf("%s:delete:%s", tctx.MessageID, id)
	if prev, exists := tctx.ExecutedWrites[requestID]; exists {
		return mustJSON(map[string]any{
			"done":     true,
			"skipped":  true,
			"resultId": prev.ResultID,
			"id":       id,
		}), "tool:delete_transaction:skipped", nil
	}

	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		reason = "Dihapus lewat asisten"
	}
	deletedTx, skipped, err := store.DeleteTransaction(ctx, id, reason, requestID)
	if err != nil {
		var domain *Error
		if errors.As(err, &domain) {
			return mustJSON(map[string]any{"done": false, "reason": domain.Message}), "tool:delete_transaction:blocked", nil
		}
		return "", "", err
	}
	if deletedTx.ID == "" {
		deletedTx = observedTx
	}

	resID := tctx.record(toolResultEntry{
		Kind: "transaction_deleted",
		Write: &toolWriteResult{
			Action:  "delete",
			Before:  observedTx,
			After:   deletedTx,
			Skipped: skipped,
		},
	})
	tctx.ExecutedWrites[requestID] = toolWriteRecord{
		ResultID: resID,
		Action:   "delete",
		TargetID: id,
	}
	tag := "tool:delete_transaction"
	if skipped {
		tag = "tool:delete_transaction:skipped"
	}
	return mustJSON(map[string]any{
		"done":     true,
		"skipped":  skipped,
		"resultId": resID,
		"id":       id,
	}), tag, nil
}

func executeUpdateTransaction(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, string, error) {
	var args updateTxToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"done": false, "reason": "Argumen JSON tidak valid."}), "tool:update_transaction:blocked", nil
	}
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return mustJSON(map[string]any{"done": false, "reason": "ID transaksi wajib diisi."}), "tool:update_transaction:blocked", nil
	}
	if args.Amount != nil && *args.Amount <= 0 {
		return mustJSON(map[string]any{"done": false, "reason": "Nominal baru harus lebih dari 0."}), "tool:update_transaction:blocked", nil
	}

	var descPtr *string
	if args.Description != nil {
		trimmedDesc := strings.TrimSpace(*args.Description)
		if trimmedDesc != "" {
			descPtr = &trimmedDesc
		}
	}
	catName := strings.TrimSpace(args.Category)
	if args.Amount == nil && descPtr == nil && catName == "" {
		return mustJSON(map[string]any{"done": false, "reason": "Tidak ada perubahan yang dikirim."}), "tool:update_transaction:blocked", nil
	}

	observedTx, ok := tctx.Observed[id]
	if !ok {
		return mustJSON(map[string]any{
			"done":   false,
			"reason": "ID transaksi belum pernah dibaca pada giliran ini. Panggil list_transactions dulu.",
		}), "tool:update_transaction:blocked", nil
	}
	if !userAskedWrite(tctx, updateVerbRe) {
		tctx.WriteBlocked = true
		return mustJSON(map[string]any{
			"done":   false,
			"reason": "User tidak meminta perubahan transaksi atau membatalkan perintah ubah.",
		}), "tool:update_transaction:blocked", nil
	}

	var catIDPtr *string
	if catName != "" {
		cats, catErr := tctx.loadCategories(ctx, store)
		if catErr != nil {
			return "", "", catErr
		}
		expenseOnly := observedTx.Type == "expense"
		cat, matched, reason := resolveToolCategory(cats, catName, expenseOnly)
		if !matched {
			return mustJSON(map[string]any{"done": false, "reason": reason}), "tool:update_transaction:blocked", nil
		}
		if observedTx.Type != "" && cat.Kind != observedTx.Type {
			return mustJSON(map[string]any{"done": false, "reason": "Kategori tidak sesuai dengan tipe transaksi."}), "tool:update_transaction:blocked", nil
		}
		catID := cat.ID
		catIDPtr = &catID
	}

	requestID := fmt.Sprintf("%s:update:%s", tctx.MessageID, id)
	if prev, exists := tctx.ExecutedWrites[requestID]; exists {
		return mustJSON(map[string]any{
			"done":     true,
			"skipped":  true,
			"resultId": prev.ResultID,
			"id":       id,
		}), "tool:update_transaction:skipped", nil
	}

	version := observedTx.Version
	if version <= 0 {
		version = 1
	}
	updatedTx, skipped, err := store.UpdateTransaction(ctx, id, UpdateTransactionInput{
		Version:     version,
		Amount:      args.Amount,
		Description: descPtr,
		CategoryID:  catIDPtr,
	}, requestID)
	if err != nil {
		var domain *Error
		if errors.As(err, &domain) {
			return mustJSON(map[string]any{"done": false, "reason": domain.Message}), "tool:update_transaction:blocked", nil
		}
		return "", "", err
	}
	if updatedTx.ID == "" {
		updatedTx = observedTx
	} else {
		tctx.Observed[id] = updatedTx
	}

	resID := tctx.record(toolResultEntry{
		Kind: "transaction_updated",
		Write: &toolWriteResult{
			Action:  "update",
			Before:  observedTx,
			After:   updatedTx,
			Skipped: skipped,
		},
	})
	tctx.ExecutedWrites[requestID] = toolWriteRecord{
		ResultID: resID,
		Action:   "update",
		TargetID: id,
	}
	tag := "tool:update_transaction"
	if skipped {
		tag = "tool:update_transaction:skipped"
	}
	return mustJSON(map[string]any{
		"done":     true,
		"skipped":  skipped,
		"resultId": resID,
		"id":       id,
	}), tag, nil
}

func findAccountByName(accounts []AccountDTO, raw string) (AccountDTO, bool) {
	trimmed := strings.TrimSpace(raw)
	for _, acc := range accounts {
		if strings.EqualFold(strings.TrimSpace(acc.Name), trimmed) {
			return acc, true
		}
	}
	normTarget := normalizeCategoryName(trimmed)
	for _, acc := range accounts {
		if normTarget != "" && normalizeCategoryName(acc.Name) == normTarget {
			return acc, true
		}
	}
	return AccountDTO{}, false
}

func accountNamesList(accounts []AccountDTO) string {
	names := make([]string, 0, len(accounts))
	for _, acc := range accounts {
		if n := strings.TrimSpace(acc.Name); n != "" {
			names = append(names, n)
		}
	}
	return strings.Join(names, ", ")
}

type preparedCreateTx struct {
	input     CreateTransactionInput
	requestID string
}

func prevalidateCreateBatch(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	calls []ai.ToolCall,
) (map[string]preparedCreateTx, map[string]string, error) {
	createCount := 0
	for _, tc := range calls {
		if tc.Function.Name == "create_transaction" {
			createCount++
		}
	}
	if createCount < 2 {
		return nil, nil, nil
	}
	preValidated := make(map[string]preparedCreateTx, createCount)
	preReject := make(map[string]string)
	for _, tc := range calls {
		if tc.Function.Name != "create_transaction" {
			continue
		}
		prep, rejectReason, err := validateCreateTransactionArgs(ctx, store, tctx, tc.Function.Arguments)
		if err != nil {
			return nil, nil, err
		}
		if rejectReason != "" {
			preReject[tc.ID] = rejectReason
			continue
		}
		preValidated[tc.ID] = prep
	}
	return preValidated, preReject, nil
}

func validateCreateTransactionArgs(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (preparedCreateTx, string, error) {
	var args createTxToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return preparedCreateTx{}, "Argumen JSON tidak valid.", nil
	}

	if isSpeculativeQuestion(strings.ToLower(tctx.CurrentText)) {
		tctx.WriteBlocked = true
		return preparedCreateTx{}, "Pertanyaan atau pengandaian tidak boleh dicatat sebagai transaksi.", nil
	}
	if negatedWriteCommand(tctx.CurrentText, createVerbRe) && !userAskedWrite(tctx, createVerbRe) {
		tctx.WriteBlocked = true
		return preparedCreateTx{}, "User melarang atau membatalkan pencatatan transaksi.", nil
	}

	if _, hasAmt := parseAmountFromText(tctx.RequestText); !hasAmt {
		return preparedCreateTx{}, "Nominal belum disebutkan user. Tanyakan nominalnya lewat finish.askUser.", nil
	}
	if args.Amount <= 0 {
		return preparedCreateTx{}, "Nominal harus lebih dari 0.", nil
	}
	if single, ok := singleAmountFromText(tctx.RequestText); ok && args.Amount != single {
		return preparedCreateTx{}, fmt.Sprintf("Nominal tidak cocok dengan teks user (Rp%s). Gunakan nominal sesuai teks user.", formatRupiahPlain(single)), nil
	}

	txType := strings.ToLower(strings.TrimSpace(args.Type))
	if txType == "" {
		txType = "expense"
	}
	if txType != "expense" && txType != "income" && txType != "transfer" {
		return preparedCreateTx{}, "Tipe transaksi harus expense, income, atau transfer.", nil
	}

	desc := strings.TrimSpace(args.Description)
	if desc == "" || isGenericDescription(desc) {
		return preparedCreateTx{}, "Deskripsi terlalu umum. Tanyakan objek transaksi yang dimaksud lewat finish.askUser.", nil
	}

	dateSource := dateCheckSourceText(tctx)
	phrase := period.ParseDatePhrase(dateSource, tctx.Now, tctx.Loc)
	if phrase.Status == period.PhraseAmbiguous {
		return preparedCreateTx{}, "Frasa tanggal ambigu. Tanyakan tanggal pastinya ke user.", nil
	}

	trimmedDate := strings.TrimSpace(args.Date)
	var occurredAt time.Time
	switch {
	case phrase.Status == period.PhraseMatched && phrase.Range.From == phrase.Range.To:
		if trimmedDate != "" && trimmedDate != phrase.Range.From {
			return preparedCreateTx{}, fmt.Sprintf("Tanggal salah. Teks user berarti %s. Panggil ulang dengan tanggal itu.", phrase.Range.From), nil
		}
		parsed, err := time.ParseInLocation("2006-01-02", phrase.Range.From, tctx.Loc)
		if err != nil {
			return preparedCreateTx{}, "Format tanggal tidak valid.", nil
		}
		occurredAt = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 12, 0, 0, 0, tctx.Loc).UTC()
	case trimmedDate != "":
		parsed, err := time.ParseInLocation("2006-01-02", trimmedDate, tctx.Loc)
		if err != nil || len(trimmedDate) != 10 {
			return preparedCreateTx{}, "Format tanggal harus YYYY-MM-DD.", nil
		}
		occurredAt = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 12, 0, 0, 0, tctx.Loc).UTC()
	default:
		if rel := parseRelativeDate(dateSource, tctx.Now, tctx.Loc); rel != nil {
			occurredAt = rel.UTC()
		} else {
			occurredAt = tctx.Now.UTC()
		}
	}

	src := "chat"
	if tctx.Source == "voice" {
		src = "voice"
	}
	in := CreateTransactionInput{
		Type:        txType,
		Amount:      args.Amount,
		Description: desc,
		OccurredAt:  &occurredAt,
		Source:      src,
	}

	if txType != "transfer" {
		if catName := strings.TrimSpace(args.Category); catName != "" {
			cats, catErr := tctx.loadCategories(ctx, store)
			if catErr != nil {
				return preparedCreateTx{}, "", catErr
			}
			cat, matched, reason := resolveToolCategory(cats, catName, txType == "expense")
			if !matched {
				return preparedCreateTx{}, reason, nil
			}
			if cat.Kind != txType {
				return preparedCreateTx{}, "Kategori tidak sesuai dengan tipe transaksi.", nil
			}
			catID := cat.ID
			in.CategoryID = &catID
		}
		if accName := strings.TrimSpace(args.Account); accName != "" {
			accounts, accErr := tctx.loadAccounts(ctx, store)
			if accErr != nil {
				return preparedCreateTx{}, "", accErr
			}
			acc, ok := findAccountByName(accounts, accName)
			if !ok {
				reason := fmt.Sprintf("Akun %q tidak ditemukan.", accName)
				if list := accountNamesList(accounts); list != "" {
					reason = fmt.Sprintf("Akun %q tidak ditemukan. Akun yang tersedia: %s.", accName, list)
				}
				return preparedCreateTx{}, reason, nil
			}
			accID := acc.ID
			in.AccountID = &accID
		}
	} else {
		accounts, accErr := tctx.loadAccounts(ctx, store)
		if accErr != nil {
			return preparedCreateTx{}, "", accErr
		}
		var fromIDPtr, toIDPtr *string
		if rawFrom := strings.TrimSpace(args.FromAccount); rawFrom != "" {
			acc, ok := findAccountByName(accounts, rawFrom)
			if !ok {
				return preparedCreateTx{}, fmt.Sprintf("Akun asal %q tidak ditemukan.", rawFrom), nil
			}
			id := acc.ID
			fromIDPtr = &id
		}
		if rawTo := strings.TrimSpace(args.ToAccount); rawTo != "" {
			acc, ok := findAccountByName(accounts, rawTo)
			if !ok {
				return preparedCreateTx{}, fmt.Sprintf("Akun tujuan %q tidak ditemukan.", rawTo), nil
			}
			id := acc.ID
			toIDPtr = &id
		}
		fromIDPtr, toIDPtr = resolveTransferAccounts(accounts, tctx.RequestText, fromIDPtr, toIDPtr)
		if fromIDPtr == nil || toIDPtr == nil || *fromIDPtr == *toIDPtr {
			return preparedCreateTx{}, "Untuk transfer, sebutkan akun asal dan akun tujuan yang berbeda lewat finish.askUser.", nil
		}
		in.FromAccountID = fromIDPtr
		in.ToAccountID = toIDPtr
	}

	dateKey := occurredAt.In(tctx.Loc).Format("2006-01-02")
	requestID := fmt.Sprintf("%s:create:%s:%d:%s:%s", tctx.MessageID, txType, args.Amount, normalizeCategoryName(desc), dateKey)
	return preparedCreateTx{
		input:     in,
		requestID: requestID,
	}, "", nil
}

func commitCreateTransaction(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	prep preparedCreateTx,
) (string, string, error) {
	if prev, exists := tctx.ExecutedWrites[prep.requestID]; exists {
		return mustJSON(map[string]any{
			"done":     true,
			"skipped":  true,
			"resultId": prev.ResultID,
			"id":       prev.TargetID,
		}), "tool:create_transaction:skipped", nil
	}

	createdTx, warnings, skipped, err := store.CreateTransaction(ctx, prep.input, prep.requestID)
	if err != nil {
		var domain *Error
		if errors.As(err, &domain) {
			return mustJSON(map[string]any{"done": false, "reason": domain.Message}), "tool:create_transaction:blocked", nil
		}
		return "", "", err
	}
	if createdTx.ID != "" {
		tctx.Observed[createdTx.ID] = createdTx
	}

	resID := tctx.record(toolResultEntry{
		Kind: "transaction_created",
		Created: &toolCreateResult{
			Transaction: createdTx,
			Warnings:    warnings,
			Skipped:     skipped,
		},
	})
	tctx.ExecutedWrites[prep.requestID] = toolWriteRecord{
		ResultID: resID,
		Action:   "create",
		TargetID: createdTx.ID,
	}
	tag := "tool:create_transaction"
	if skipped {
		tag = "tool:create_transaction:skipped"
	}
	return mustJSON(map[string]any{
		"done":     true,
		"skipped":  skipped,
		"resultId": resID,
		"id":       createdTx.ID,
	}), tag, nil
}

func executeCreateTransaction(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, string, error) {
	prep, rejectReason, err := validateCreateTransactionArgs(ctx, store, tctx, rawArgs)
	if err != nil {
		return "", "", err
	}
	if rejectReason != "" {
		return mustJSON(map[string]any{"done": false, "reason": rejectReason}), "tool:create_transaction:blocked", nil
	}
	return commitCreateTransaction(ctx, store, tctx, prep)
}

func appendGroundedRupiah(b *strings.Builder, v int64) {
	if v < 0 {
		abs := formatRupiahPlain(-v)
		fmt.Fprintf(b, "Rp%s -Rp%s Rp-%s ", abs, abs, abs)
		return
	}
	fmt.Fprintf(b, "Rp%s ", formatRupiahPlain(v))
}

func toolTurnGroundingContext(tctx *toolTurnContext, history []ai.ToolMessage) string {
	var b strings.Builder
	for _, entry := range tctx.Results {
		if rendered, _ := renderToolResult(entry); rendered != "" {
			b.WriteString(rendered)
			b.WriteByte('\n')
		}
		if entry.Summary != nil {
			for _, v := range []int64{
				entry.Summary.Summary.Income,
				entry.Summary.Summary.Expense,
				entry.Summary.Summary.Net,
				entry.Summary.FilteredTotal,
			} {
				appendGroundedRupiah(&b, v)
			}
			for _, c := range entry.Summary.Categories {
				appendGroundedRupiah(&b, c.Total)
			}
		}
		if entry.BudgetStatus != nil && entry.BudgetStatus.Budget != nil {
			bud := entry.BudgetStatus.Budget
			for _, v := range []int64{
				bud.OverallLimit, bud.Spent, bud.Remaining, bud.Unallocated,
			} {
				appendGroundedRupiah(&b, v)
			}
			for _, c := range bud.Categories {
				for _, v := range []int64{c.Limit, c.Spent, c.Remaining} {
					appendGroundedRupiah(&b, v)
				}
			}
		}
		if entry.Forecast != nil {
			fc := entry.Forecast
			for _, v := range []int64{
				fc.BaselineIncome, fc.BaselineExpense, fc.BaselineNet,
				fc.ScheduledReceivables, fc.ScheduledPayables,
				fc.OverdueReceivables, fc.OverduePayables,
				fc.EstimatedIncome, fc.EstimatedExpense, fc.EstimatedNet,
			} {
				appendGroundedRupiah(&b, v)
			}
		}
		if entry.BurnRate != nil {
			br := entry.BurnRate
			for _, v := range []int64{
				br.CurrentBalance, br.PeriodExpense, br.ScheduledPayables,
				br.DailyBurnRate, br.SafeDailySpend,
				br.ProjectedRemainingExpense, br.ProjectedEndBalance,
			} {
				appendGroundedRupiah(&b, v)
			}
		}
		if entry.Health != nil {
			h := entry.Health
			for _, v := range []int64{
				h.EmergencyFund.LiquidBalance,
				h.EmergencyFund.AverageMonthlyExpense,
				h.EmergencyFund.RecommendedFund,
				h.EmergencyFund.Shortfall,
				h.DebtRatio.TotalUnpaidPayables,
				h.DebtRatio.CurrentCyclePayables,
				h.DebtRatio.OverduePayables,
				h.DebtRatio.AverageMonthlyIncome,
				h.SavingsRate.PeriodIncome,
				h.SavingsRate.PeriodExpense,
				h.SavingsRate.PeriodNet,
			} {
				appendGroundedRupiah(&b, v)
			}
		}
		if entry.Alerts != nil {
			a := entry.Alerts
			for _, v := range []int64{
				a.DebtSummary.OverduePayableTotal,
				a.DebtSummary.DueSoonPayableTotal,
				a.DebtSummary.OverdueReceivableTotal,
				a.DebtSummary.DueSoonReceivableTotal,
				a.DebtSummary.DueSubscriptionTotal,
				a.Cashflow.PeriodIncome,
				a.Cashflow.PeriodExpense,
				a.Cashflow.PeriodNet,
				a.Cashflow.ProjectedEndBalance,
				a.Cashflow.DailyBurnRate,
				a.Cashflow.SafeDailySpend,
			} {
				appendGroundedRupiah(&b, v)
			}
			for _, item := range a.Items {
				if item.Amount != nil {
					appendGroundedRupiah(&b, *item.Amount)
				}
			}
		}
		if entry.Comparison != nil {
			comp := entry.Comparison.Comparison
			for _, v := range []int64{
				comp.Current.Income, comp.Current.Expense, comp.Current.Net,
				comp.Prior.Income, comp.Prior.Expense, comp.Prior.Net,
				comp.Delta.Income, comp.Delta.Expense, comp.Delta.Net,
			} {
				appendGroundedRupiah(&b, v)
			}
		}
		if len(entry.Balances) > 0 {
			var total int64
			for _, acc := range entry.Balances {
				total += acc.Balance
				appendGroundedRupiah(&b, acc.Balance)
			}
			appendGroundedRupiah(&b, total)
		}
	}
	for _, msg := range history {
		if strings.TrimSpace(msg.Content) != "" {
			b.WriteString(msg.Content)
			b.WriteByte('\n')
		}
	}
	b.WriteString(tctx.RequestText)
	b.WriteByte('\n')
	cleanedReq := explicitISODateRe.ReplaceAllString(tctx.RequestText, " ")
	for _, match := range anyAmountRe.FindAllStringSubmatch(cleanedReq, -1) {
		if parsed, ok := parseRupiahNumber(match[1], match[2]); ok && parsed > 0 {
			fmt.Fprintf(&b, "Rp%s ", formatRupiahPlain(parsed))
		}
	}
	return b.String()
}

func finalizeToolOutcome(tctx *toolTurnContext, finish finishToolArgs, groundingContext string) (string, Card) {
	if ask := sanitizePlainText(finish.AskUser, 400); ask != "" {
		return ask, Card{
			Type:       "clarification",
			Title:      "Perlu info tambahan",
			Body:       ask,
			NeedsReply: true,
		}
	}

	validIDs := make([]string, 0, len(finish.ResultIDs))
	seen := make(map[string]struct{}, len(finish.ResultIDs))
	for _, id := range finish.ResultIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, duplicate := seen[trimmed]; duplicate {
			continue
		}
		if _, ok := tctx.Results[trimmed]; ok {
			seen[trimmed] = struct{}{}
			validIDs = append(validIDs, trimmed)
		}
	}

	if len(validIDs) == 0 {
		if tctx.WriteBlocked || isNegatedWriteTurn(tctx) {
			msg := sanitizeFinishNote(finish.Note)
			if msg == "" {
				if adv := sanitizePlainText(finish.Advice, 400); adv != "" && !tctx.AdviceRejected && !hasUngroundedRupiah(adv, groundingContext) {
					msg = adv
				}
			}
			if msg == "" {
				msg = "Baik, tidak ada perubahan data yang dilakukan."
			}
			return msg, Card{
				Type:  "recommendation",
				Title: "Tidak ada perubahan",
				Body:  msg,
			}
		}
		if advice := sanitizePlainText(finish.Advice, 1800); advice != "" {
			if tctx.AdviceRejected || hasUngroundedRupiah(advice, groundingContext) {
				msg := "Aku tidak bisa memastikan angka itu dari data backend. Coba minta ringkasan periode tertentu."
				return msg, Card{
					Type:  "recommendation",
					Title: "Angka belum terverifikasi",
					Body:  msg,
				}
			}
			return advice, Card{}
		}
		msg := "Maaf, saya belum menemukan datanya. Bisa sebutkan periode dan kategorinya?"
		return msg, Card{
			Type:       "clarification",
			Title:      "Data belum ditemukan",
			Body:       msg,
			NeedsReply: true,
		}
	}

	sections := make([]string, 0, len(validIDs)+2)
	if note := sanitizeFinishNote(finish.Note); note != "" {
		sections = append(sections, note)
	}

	var (
		card            Card
		createdItems    []TransactionDTO
		createdWarnings []Warning
	)
	for _, id := range validIDs {
		entry := tctx.Results[id]
		rendered, c := renderToolResult(entry)
		if rendered != "" {
			sections = append(sections, rendered)
		}
		if entry.Kind == "transaction_created" && entry.Created != nil {
			createdItems = append(createdItems, entry.Created.Transaction)
			createdWarnings = append(createdWarnings, entry.Created.Warnings...)
		}
		card = c
	}

	if advice := sanitizePlainText(finish.Advice, 1800); advice != "" && !tctx.AdviceRejected && !hasUngroundedRupiah(advice, groundingContext) {
		sections = append(sections, advice)
	}

	reply := strings.Join(sections, "\n\n")
	if len(createdItems) >= 2 && card.Type == "transaction_result" {
		first := createdItems[0]
		card = Card{
			Type:        "transaction_result",
			Title:       fmt.Sprintf("%d transaksi dicatat", len(createdItems)),
			Body:        reply,
			Transaction: &first,
			Items:       createdItems,
			Warnings:    createdWarnings,
		}
	}
	return reply, card
}

func renderToolResult(entry toolResultEntry) (string, Card) {
	switch entry.Kind {
	case "expense_summary":
		sum := entry.Summary
		if sum == nil {
			return "", Card{}
		}
		if sum.FilteredCategory != "" {
			var body string
			if sum.FilteredTotal == 0 {
				body = fmt.Sprintf("Belum ada pengeluaran kategori **%s** pada %s.", sum.FilteredCategory, sum.Period.Label)
			} else {
				body = fmt.Sprintf("Pengeluaran kategori **%s** pada %s: Rp%s (%d transaksi).",
					sum.FilteredCategory, sum.Period.Label, formatRupiahPlain(sum.FilteredTotal), sum.FilteredCount)
			}
			return body, Card{
				Type:       "financial_summary",
				Title:      fmt.Sprintf("Ringkasan %s (%s)", sum.FilteredCategory, sum.Period.Label),
				Summary:    &sum.Summary,
				Period:     &sum.Period,
				Categories: sum.Categories,
			}
		}

		var b strings.Builder
		fmt.Fprintf(&b, "Ringkasan %s: pengeluaran Rp%s, pemasukan Rp%s, selisih %s.",
			sum.Period.Label,
			formatRupiahPlain(sum.Summary.Expense),
			formatRupiahPlain(sum.Summary.Income),
			formatSignedRupiahPlain(sum.Summary.Net),
		)
		if len(sum.Categories) > 0 {
			b.WriteString("\n\nPengeluaran per kategori teratas:")
			limit := min(4, len(sum.Categories))
			for _, c := range sum.Categories[:limit] {
				fmt.Fprintf(&b, "\n- **%s**: Rp%s (%.0f%%)", c.Name, formatRupiahPlain(c.Total), c.Percent*100)
			}
		}
		return b.String(), Card{
			Type:       "financial_summary",
			Title:      "Ringkasan " + sum.Period.Label,
			Summary:    &sum.Summary,
			Period:     &sum.Period,
			Categories: sum.Categories,
		}

	case "transaction_list":
		list := entry.Transactions
		if list == nil {
			return "", Card{}
		}
		catLabel := ""
		if list.Category != "" {
			catLabel = " kategori **" + list.Category + "**"
		}
		if len(list.Items) == 0 {
			return fmt.Sprintf("Belum ada transaksi%s pada %s.", catLabel, list.Period.Label), Card{
				Type:   "historical_search",
				Title:  "Daftar transaksi",
				Body:   "Transaksi pada " + list.Period.Label,
				Period: &list.Period,
				Items:  list.Items,
			}
		}
		var total int64
		for _, item := range list.Items {
			total += item.Amount
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Ditemukan %d transaksi%s pada %s (total Rp%s):",
			len(list.Items), catLabel, list.Period.Label, formatRupiahPlain(total))
		limit := min(maxRenderTxRows, len(list.Items))
		for _, item := range list.Items[:limit] {
			fmt.Fprintf(&b, "\n- **%s** (%s): Rp%s",
				item.Description, shortISODate(item.OccurredAt), formatRupiahPlain(item.Amount))
		}
		if len(list.Items) > limit {
			fmt.Fprintf(&b, "\n\nMenampilkan %d dari %d transaksi.", limit, len(list.Items))
		}
		return b.String(), Card{
			Type:   "historical_search",
			Title:  "Daftar transaksi",
			Body:   "Transaksi pada " + list.Period.Label,
			Period: &list.Period,
			Items:  list.Items,
		}
	case "transaction_created":
		c := entry.Created
		if c == nil {
			return "", Card{}
		}
		tx := c.Transaction
		body := fmt.Sprintf("Siap, **%s** sebesar Rp%s (%s) sudah dicatat.",
			tx.Description, formatRupiahPlain(tx.Amount), shortISODate(tx.OccurredAt))
		if len(c.Warnings) > 0 && c.Warnings[0].Message != "" {
			body += " " + strings.TrimSuffix(c.Warnings[0].Message, ".") + "."
		}
		return body, Card{
			Type:        "transaction_result",
			Title:       "Tercatat: " + tx.Description,
			Body:        body,
			Transaction: &tx,
			Warnings:    c.Warnings,
		}
	case "transaction_deleted":
		w := entry.Write
		if w == nil {
			return "", Card{}
		}
		tx := w.After
		if tx.ID == "" {
			tx = w.Before
		}
		body := fmt.Sprintf("Transaksi **%s** (%s) sebesar Rp%s sudah dihapus.",
			tx.Description, shortISODate(tx.OccurredAt), formatRupiahPlain(tx.Amount))
		return body, Card{
			Type:        "transaction_result",
			Title:       "Dihapus: " + tx.Description,
			Body:        body,
			Transaction: &tx,
		}
	case "transaction_updated":
		w := entry.Write
		if w == nil {
			return "", Card{}
		}
		after := w.After
		if after.ID == "" {
			after = w.Before
		}
		var changes []string
		if after.Amount != w.Before.Amount {
			changes = append(changes, fmt.Sprintf("nominal Rp%s menjadi Rp%s",
				formatRupiahPlain(w.Before.Amount), formatRupiahPlain(after.Amount)))
		}
		if after.Description != w.Before.Description {
			changes = append(changes, fmt.Sprintf("deskripsi %q menjadi %q",
				w.Before.Description, after.Description))
		}
		if ptrStringValue(after.CategoryName) != ptrStringValue(w.Before.CategoryName) && ptrStringValue(after.CategoryName) != "" {
			changes = append(changes, "kategori menjadi "+ptrStringValue(after.CategoryName))
		}
		if len(changes) == 0 {
			changes = append(changes, "data transaksi diperbarui")
		}
		body := fmt.Sprintf("Transaksi **%s** (%s) sudah diperbarui (%s).",
			after.Description, shortISODate(after.OccurredAt), strings.Join(changes, ", "))
		return body, Card{
			Type:        "transaction_result",
			Title:       "Diperbarui: " + after.Description,
			Body:        body,
			Transaction: &after,
		}
	default:
		if rendered, card, ok := renderDomainReadToolResult(entry); ok {
			return rendered, card
		}
		return "", Card{}
	}
}

type parallelReadResult struct {
	content  string
	rejected bool
}

func runParallelReadToolPrefix(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	calls []ai.ToolCall,
) ([]parallelReadResult, error) {
	prefixLen := 0
	for prefixLen < len(calls) && isReadToolName(calls[prefixLen].Function.Name) {
		prefixLen++
	}
	if prefixLen < 2 {
		return nil, nil
	}

	results := make([]parallelReadResult, prefixLen)
	subs := make([]*toolTurnContext, prefixLen)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(5)
	for i := 0; i < prefixLen; i++ {
		tc := calls[i]
		sub := tctx.forkForParallelRead(tctx.nextID + i)
		subs[i] = sub
		g.Go(func() error {
			content, rejected, _, err := dispatchReadTool(gctx, store, sub, tc)
			if err != nil {
				return err
			}
			results[i] = parallelReadResult{
				content:  content,
				rejected: rejected,
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	for _, sub := range subs {
		tctx.mergeParallelRead(sub)
	}
	return results, nil
}

func isReadToolName(name string) bool {
	switch name {
	case "get_expense_summary",
		"list_transactions",
		"get_balances",
		"get_budget_status",
		"list_unpaid_invoices",
		"get_cash_flow_forecast",
		"get_burn_rate",
		"get_financial_health",
		"get_alerts",
		"compare_spending",
		"get_largest_transactions",
		"get_unusual_spending":
		return true
	default:
		return false
	}
}

func dispatchReadTool(
	ctx context.Context,
	store assistantToolStore,
	tctx *toolTurnContext,
	tc ai.ToolCall,
) (content string, rejected bool, handled bool, err error) {
	switch tc.Function.Name {
	case "get_expense_summary":
		content, rejected, err = executeGetExpenseSummary(ctx, store, tctx, tc.Function.Arguments)
		return content, rejected, true, err
	case "list_transactions":
		content, rejected, err = executeListTransactions(ctx, store, tctx, tc.Function.Arguments)
		return content, rejected, true, err
	case "get_balances":
		content, rejected, err = executeGetBalances(ctx, store, tctx)
		return content, rejected, true, err
	case "get_budget_status":
		content, rejected, err = executeGetBudgetStatus(ctx, store, tctx, tc.Function.Arguments)
		return content, rejected, true, err
	case "list_unpaid_invoices":
		content, rejected, err = executeListUnpaidInvoices(ctx, store, tctx, tc.Function.Arguments)
		return content, rejected, true, err
	case "get_cash_flow_forecast":
		content, rejected, err = executeGetCashFlowForecast(ctx, store, tctx)
		return content, rejected, true, err
	case "get_burn_rate":
		content, rejected, err = executeGetBurnRate(ctx, store, tctx)
		return content, rejected, true, err
	case "get_financial_health":
		content, rejected, err = executeGetFinancialHealth(ctx, store, tctx)
		return content, rejected, true, err
	case "get_alerts":
		content, rejected, err = executeGetAlerts(ctx, store, tctx)
		return content, rejected, true, err
	case "compare_spending":
		content, rejected, err = executeCompareSpending(ctx, store, tctx, tc.Function.Arguments)
		return content, rejected, true, err
	case "get_largest_transactions":
		content, rejected, err = executeGetLargestTransactions(ctx, store, tctx, tc.Function.Arguments)
		return content, rejected, true, err
	case "get_unusual_spending":
		content, rejected, err = executeGetUnusualSpending(ctx, store, tctx, tc.Function.Arguments)
		return content, rejected, true, err
	default:
		return "", false, false, nil
	}
}

func recordReadToolCall(trace []string, messages []ai.ToolMessage, callID, name, content string, rejected bool) ([]string, []ai.ToolMessage) {
	tag := "tool:" + name
	if rejected {
		tag += ":rejected"
	}
	return append(trace, tag), append(messages, ai.ToolMessage{
		Role:       "tool",
		ToolCallID: callID,
		Content:    content,
	})
}

func ptrStringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func sanitizePlainText(s string, maxLen int) string {
	clean := strings.TrimSpace(strings.ReplaceAll(s, "\u2014", " - "))
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if len(runes) > maxLen {
		return strings.TrimSpace(string(runes[:maxLen]))
	}
	return clean
}

// sanitizeFinishNote enforces Guard 3: model filler must never carry digits,
// currency units, or dates so numbers come exclusively from query rendering.
func sanitizeFinishNote(note string) string {
	clean := sanitizePlainText(note, 400)
	if clean == "" {
		return ""
	}
	for _, r := range clean {
		if unicode.IsDigit(r) {
			return ""
		}
	}
	lower := strings.ToLower(clean)
	for _, w := range strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		switch w {
		case "rp", "idr", "ribu", "juta":
			return ""
		}
	}
	return clean
}

func isBudgetProposalRequest(lower string) bool {
	if (!strings.Contains(lower, "budget") && !strings.Contains(lower, "anggaran")) ||
		containsAny(lower, "kalau", "kalo", "apakah", "gimana", "bagaimana", "boros", "wajar") {
		return false
	}
	words := wordSet(lower)
	if hasAnyWord(words, "ubah", "diubah", "rubah", "dirubah", "ganti", "diganti",
		"atur", "naikkan", "turunkan", "set", "usulkan", "tambah", "tambahkan",
		"potong", "kurangi") {
		return true
	}
	if containsAny(lower, "buat budget", "buat anggaran", "bikin budget", "bikin anggaran") {
		return true
	}
	if _, hasAmt := parseAmountFromText(lower); hasAmt && !hasAnyWord(words, "berapa", "sisa", "cek", "status", "melebihi") {
		return true
	}
	return false
}

// isNonReadToolIntent filters out explicit delete/proposal commands, unsupported
// features, and consultation/create turns not yet migrated to the read tool loop.
func isNonReadToolIntent(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" || isUpcomingSpendingAdvice(text) || isBudgetProposalRequest(lower) {
		return true
	}
	for _, excluded := range []string{
		"hapus", "buang", "hilangkan", "batalkan",
		"mutasi", "rekonsiliasi",
		"boros", "wajar", "saran", "menurutmu", "sebaiknya", "tips", "investasi",
	} {
		if strings.Contains(lower, excluded) {
			return true
		}
	}
	if strings.Contains(lower, "apa itu") || strings.Contains(lower, "pengertian ") {
		return true
	}
	if strings.Contains(lower, "dana darurat") && !containsAny(lower, "saya", "aku", "ku", "cek", "berapa", "cukup", "status", "runway", "lihat") {
		return true
	}
	if strings.Contains(lower, "bagaimana") && !strings.HasPrefix(lower, "bagaimana dengan ") {
		return true
	}
	if strings.Contains(lower, "gimana") && !strings.HasPrefix(lower, "gimana kalau ") && !strings.HasPrefix(lower, "gimana dengan ") {
		return true
	}

	words := wordSet(lower)
	queryMarkers := containsAny(lower, "berapa", "total", "ringkasan", "summary", "daftar", "riwayat", "lihat transaksi", "cek transaksi", "tampilkan")
	if _, hasAmount := parseAmountFromText(text); hasAmount && !queryMarkers {
		if hasAnyWord(words, "catat", "beli", "bayar", "jajan", "makan", "minum", "terima", "gaji", "tambah", "abis", "keluar", "transfer", "nabung", "pindah") {
			return true
		}
	}
	if hasAnyWord(words, "kalau", "kalo") && !strings.Contains(lower, "pengeluaran") {
		if _, hasAmount := parseAmountFromText(text); hasAmount || hasAnyWord(words, "beli", "nabung", "bayar", "ambil", "cicil") {
			return true
		}
	}
	if strings.Contains(lower, "cari ") && !strings.Contains(lower, "pengeluaran") && !strings.Contains(lower, "transaksi") {
		return true
	}
	return false
}

// isReadToolDataQuestion selects data questions answered by the read tools in
// the tool loop, leaving proposals, consultations, and specialized creates out.
func isReadToolDataQuestion(text string) bool {
	if isNonReadToolIntent(text) {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(text))
	words := wordSet(lower)

	if containsAny(lower,
		"pengeluaran", "ringkasan", "summary",
		"saldo",
		"budget", "anggaran",
		"invoice", "faktur", "piutang", "jatuh tempo", "belum dibayar", "belum lunas",
		"estimasi", "proyeksi", "prediksi", "perkiraan", "forecast", "cash flow", "arus kas",
		"burn rate", "laju pengeluaran", "batas aman", "saldo akhir", "cukup sampai gajian", "habis kapan", "kapan habis",
		"kesehatan keuangan", "financial health", "runway", "rasio utang", "debt to income", "rasio tabungan",
		"peringatan", "pengingat", "alert", "notifikasi",
		"siklus ini", "siklus lalu",
		"mengapa", "kenapa", "penyebab", "banding", "naik", "meningkat", "turun", "melonjak",
		"paling besar", "termahal", "terbesar",
		"tidak biasa", "menyimpang", "aneh", "unusual", "anomali",
		"cari transaksi",
	) {
		return true
	}
	if strings.Contains(lower, "dana darurat") && containsAny(lower, "saya", "aku", "ku", "cek", "berapa", "cukup", "status", "runway", "lihat") {
		return true
	}
	if strings.Contains(lower, "tagihan") && !hasAnyWord(words, "bayar", "catat", "beli") {
		return true
	}
	if strings.Contains(lower, "bulan depan") && hasAnyWord(words, "keuangan", "pengeluaran", "pemasukan") {
		return true
	}
	if containsAny(lower, "daftar transaksi", "lihat transaksi", "cek transaksi", "tampilkan transaksi", "riwayat transaksi") {
		return true
	}
	if strings.Contains(lower, "transaksi") && hasAnyWord(words, "kemarin", "lusa", "hari", "minggu", "bulan") {
		return true
	}
	return false
}

func isReadToolFollowUp(text string, now time.Time, loc *time.Location, categories []CategoryDTO) bool {
	return isReadToolFollowUpWithPayday(text, now, loc, 1, categories)
}

func isReadToolFollowUpWithPayday(text string, now time.Time, loc *time.Location, paydayDay int, categories []CategoryDTO) bool {
	if isNonReadToolIntent(text) {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if period.ParseDatePhraseWithPayday(trimmed, now, loc, paydayDay).Status != period.PhraseNone || explicitISODateRe.MatchString(trimmed) {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"kalau ", "kalo ", "bagaimana dengan ", "gimana kalau ", "gimana dengan ", "untuk ", "kategori ", "yang "} {
		if strings.HasPrefix(lower, prefix) && len(strings.Fields(lower)) <= 6 {
			return true
		}
	}
	cleaned := lower
	for _, repl := range []string{"kalau", "kalo", "bagaimana dengan", "gimana", "untuk", "kategori", "yang", "terus", "trus", "?", "."} {
		cleaned = strings.ReplaceAll(cleaned, repl, " ")
	}
	cleaned = strings.TrimSpace(cleaned)
	if cleaned != "" && len(categories) > 0 {
		if _, matched, _ := resolveToolCategory(categories, cleaned, false); matched {
			return true
		}
	}
	return false
}

// isWriteToolRequest selects user requests asking to delete/void or edit an
// existing transaction, excluding budgets, accounts, invoices, and ordinary creates.
func isWriteToolRequest(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	for _, stop := range []string{
		"budget", "anggaran", "akun", "profil", "pengaturan",
		"invoice", "faktur", "tagihan", "mutasi", "rekonsiliasi",
		"saldo", "estimasi", "proyeksi", "forecast", "cash flow", "arus kas",
	} {
		if strings.Contains(lower, stop) {
			return false
		}
	}
	words := wordSet(lower)
	if hasAnyWord(words, "hapus", "dihapus", "hapuskan", "buang", "hilangkan", "batalkan", "void",
		"ubah", "diubah", "rubah", "dirubah", "edit", "koreksi", "perbaiki") {
		return true
	}
	if hasAnyWord(words, "ganti", "diganti") &&
		containsAny(lower, "transaksi", "harga", "nominal", "deskripsi", "jadi", "menjadi", "catatan", "pengeluaran", "pemasukan") {
		return true
	}
	if hasAnyWord(words, "salah") && hasAnyWord(words, "seharusnya", "harusnya") {
		return true
	}
	return false
}

// isCreateToolRequest selects actual transaction recording commands/reports while
// keeping speculative questions, analytics, and specialized domains out.
func isCreateToolRequest(text string) bool {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	if lower == "" || isSpeculativeQuestion(lower) || isWriteToolRequest(text) || isReadToolDataQuestion(text) {
		return false
	}
	for _, excluded := range []string{
		"budget", "anggaran", "invoice", "faktur", "tagihan", "piutang",
		"saldo", "estimasi", "proyeksi", "prediksi", "forecast", "cash flow", "arus kas",
		"burn rate", "laju pengeluaran", "batas aman", "saldo akhir", "cukup sampai gajian",
		"kesehatan keuangan", "financial health", "runway", "rasio utang", "debt to income", "rasio tabungan",
		"peringatan", "pengingat", "alert", "notifikasi",
		"mutasi", "rekonsiliasi",
		"berapa", "ringkasan", "total", "summary", "daftar", "riwayat",
		"cari ", "cek ", "lihat ", "tampilkan",
		"mengapa", "kenapa", "penyebab", "banding", "naik", "meningkat", "turun", "melonjak",
		"paling besar", "termahal", "terbesar",
		"tidak biasa", "menyimpang", "aneh", "unusual", "anomali",
		"boros", "wajar", "saran", "menurutmu", "sebaiknya", "tips", "investasi", "dana darurat",
	} {
		if strings.Contains(lower, excluded) {
			return false
		}
	}
	if strings.HasPrefix(lower, "catat ") || strings.HasPrefix(lower, "jangan catat") {
		return true
	}
	_, hasAmt := parseAmountFromText(text)
	if !hasAmt {
		return false
	}
	words := wordSet(lower)
	return hasAnyWord(words, "catat", "beli", "bayar", "jajan", "makan", "minum", "terima", "gaji",
		"tambah", "tambahkan", "abis", "habis", "keluar", "transfer", "nabung", "pindah", "isi", "topup")
}

func shouldRouteToToolLoop(
	text string,
	mergedRequestText string,
	lastTurnUsedReadTool bool,
	now time.Time,
	loc *time.Location,
	categories []CategoryDTO,
) (useLoop bool, isFollowUp bool, isWrite bool) {
	return shouldRouteToToolLoopWithPayday(text, mergedRequestText, lastTurnUsedReadTool, now, loc, 1, categories)
}

func shouldRouteToToolLoopWithPayday(
	text string,
	mergedRequestText string,
	lastTurnUsedReadTool bool,
	now time.Time,
	loc *time.Location,
	paydayDay int,
	categories []CategoryDTO,
) (useLoop bool, isFollowUp bool, isWrite bool) {
	if strings.TrimSpace(text) == "" || isUpcomingSpendingAdvice(text) {
		return false, false, false
	}
	if isWriteToolRequest(text) || isCreateToolRequest(text) || isBudgetProposalRequest(strings.ToLower(text)) {
		return true, false, true
	}
	if mergedRequestText != text {
		mergedWrite := isWriteToolRequest(mergedRequestText) ||
			isCreateToolRequest(mergedRequestText) ||
			isBudgetProposalRequest(strings.ToLower(mergedRequestText))
		return true, true, mergedWrite
	}
	if lastTurnUsedReadTool && !isReadToolDataQuestion(text) && isReadToolFollowUpWithPayday(text, now, loc, paydayDay, categories) {
		return true, true, false
	}
	return true, false, false
}

func shouldRouteToReadToolLoop(
	text string,
	mergedRequestText string,
	lastTurnUsedReadTool bool,
	now time.Time,
	loc *time.Location,
	categories []CategoryDTO,
) (useLoop bool, isFollowUp bool) {
	useLoop, isFollowUp, _ = shouldRouteToToolLoop(text, mergedRequestText, lastTurnUsedReadTool, now, loc, categories)
	return useLoop, isFollowUp
}

func looksLikeDataQuestion(text string) bool {
	if isReadToolDataQuestion(text) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(text))
	return containsAny(lower, "berapa", "total", "pengeluaran", "daftar transaksi", "riwayat transaksi", "lihat transaksi")
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
