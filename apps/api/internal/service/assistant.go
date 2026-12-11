package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/fisca-app/fisca/apps/api/internal/ai"
	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

// AssistantRequest is the POST /assistant/messages body.
type AssistantRequest struct {
	ConversationID string `json:"conversationId"`
	Text           string `json:"text"`
	Source         string `json:"source"` // text | voice
}

// Card is the visual contract consumed by the assistant screen (plan.md §7.3).
type Card struct {
	Type       string `json:"type"`
	Title      string `json:"title"`
	Body       string `json:"body,omitempty"`
	Amount     int64  `json:"amount,omitempty"`
	Currency   string `json:"currency,omitempty"`
	NeedsReply bool   `json:"needsReply,omitempty"`

	Transaction *TransactionDTO        `json:"transaction,omitempty"`
	Summary     *SummaryDTO            `json:"summary,omitempty"`
	Period      *PeriodDTO             `json:"period,omitempty"`
	Budget      *BudgetDTO             `json:"budget,omitempty"`
	Proposal    *BudgetProposalDTO     `json:"proposal,omitempty"`
	Unusual     *UnusualSpendingDTO    `json:"unusual,omitempty"`
	Comparison  *SpendingComparisonDTO `json:"comparison,omitempty"`
	Forecast    *CashFlowForecastDTO   `json:"forecast,omitempty"`

	Categories []CategorySpendDTO `json:"categories,omitempty"`
	// Accounts menopang kartu saldo: daftar nama + saldo per akun hasil
	// hitungan backend (ListAccountBalances), bukan angka karangan model.
	Accounts []AccountDTO `json:"accounts,omitempty"`
	// Trend meneruskan monthlyTrend backend untuk chart mini di kartu
	// ringkasan (analisis interaktif; angka tetap hasil hitungan backend).
	Trend         []MonthlyTotalDTO `json:"trend,omitempty"`
	Items         []TransactionDTO  `json:"items,omitempty"`
	Invoices      []InvoiceDTO      `json:"invoices,omitempty"`
	Warnings      []Warning         `json:"warnings,omitempty"`
	MissingFields []string          `json:"missingFields,omitempty"`

	DraftID   string          `json:"draftId,omitempty"`
	DraftData json.RawMessage `json:"draft,omitempty"`

	// Proposed carries the edit a confirmation card would apply, so the client
	// sends exactly what the user saw instead of re-parsing the sentence.
	Proposed *TransactionPatchDTO `json:"proposed,omitempty"`
}

// TransactionPatchDTO is the subset of Transaction that a confirmation card can
// change. Fields are pointers so "not changed" and "set to empty" stay distinct.
type TransactionPatchDTO struct {
	Amount      *int64  `json:"amount,omitempty"`
	Description *string `json:"description,omitempty"`
}

// AssistantResponse is what the UI renders.
type AssistantResponse struct {
	ConversationID string   `json:"conversationId"`
	MessageID      string   `json:"messageId"`
	Reply          string   `json:"reply"`
	Card           Card     `json:"card"`
	ToolTrace      []string `json:"toolTrace"`
}

// ConversationDTO is one thread in the sidebar.
type ConversationDTO struct {
	ID            string  `json:"id"`
	Title         *string `json:"title"`
	CreatedAt     string  `json:"createdAt"`
	LastMessageAt string  `json:"lastMessageAt"`
}

// MessageDTO is one persisted message.
type MessageDTO struct {
	ID        string          `json:"id"`
	Role      string          `json:"role"`
	Content   *string         `json:"content"`
	Card      json.RawMessage `json:"card,omitempty"`
	CreatedAt string          `json:"createdAt"`
}

// DraftDTO is an unresolved clarification, never part of any aggregate.
type DraftDTO struct {
	ID            string   `json:"id"`
	MissingFields []string `json:"missingFields"`
	Status        string   `json:"status"`
}

var anyAmountRe = regexp.MustCompile(`(?i)(?:rp\.?\s*)?([0-9][0-9.,]*)\s*(rb|ribu|k|jt|juta)?`)
var rupiahAnswerRe = regexp.MustCompile(`(?i)Rp\s*(-?[0-9]{1,3}(?:\.[0-9]{3})+)([,.][0-9]+)?`)

// HandleMessage interprets a chat/voice message, performs the action, stores
// both messages, and returns a card. Read-only context gathering and the initial
// AI call run outside the write transaction. If a pending draft is unexpectedly
// not handled inside that transaction, intent interpretation falls back there.
func (s *Service) HandleMessage(ctx context.Context, q *generated.Queries, userID uuid.UUID, in AssistantRequest, wc WriteContext) (AssistantResponse, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return AssistantResponse{}, Invalid("text", "Pesan tidak boleh kosong")
	}
	if len([]rune(text)) > 2000 {
		return AssistantResponse{}, Invalid("text", "Pesan maksimal 2000 karakter")
	}
	if in.Source == "" {
		in.Source = "text"
	}
	if in.Source != "text" && in.Source != "voice" {
		return AssistantResponse{}, Invalid("source", "Source harus text atau voice")
	}

	readQ := s.poolOr(q)
	var preConv *generated.AssistantConversation
	var convID pgtype.UUID
	if strings.TrimSpace(in.ConversationID) != "" {
		c, err := s.ensureConversation(ctx, readQ, userID, in.ConversationID, text)
		if err != nil {
			return AssistantResponse{}, err
		}
		preConv = &c
		convID = c.ID
	}

	corr := detectCorrection(text)
	// A correction only counts once its target exists; otherwise the sentence
	// is a new transaction ("ganti oli motor ke bengkel 150rb"), not an edit.
	if corr.match && !s.correctionTargetFound(ctx, readQ, userID, corr) {
		corr.match = false
	}
	var (
		intent           ai.Intent
		trace            []string
		groundingContext string
		toolHandled      bool
		toolReply        string
		toolCard         Card
		toolMessages     []ai.ToolMessage
	)
	draftPending := false
	if !corr.match && convID.Valid && !draftStartsNewTopic(text) {
		if draft, err := readQ.GetPendingDraft(ctx, pgUUIDValue(userID)); err == nil &&
			(!draft.ConversationID.Valid || draft.ConversationID == convID) {
			draftPending = true
		}
	}
	if !draftPending {
		switch {
		case isUpcomingSpendingAdvice(text):
			intent = ai.Intent{Kind: "weekly_spending_advice"}
			trace = []string{"intent", "weekly_spending_advice"}
		case s.AI != nil && s.AI.Available():
			outcome, matched, toolErr := s.tryHandleDataQuestionWithTools(ctx, readQ, userID, convID, text, in.Source, wc)
			if matched {
				if toolErr == nil {
					toolHandled = true
					toolReply = outcome.Reply
					toolCard = outcome.Card
					trace = outcome.Trace
					toolMessages = outcome.Messages
				} else if corr.match {
					trace = []string{"tool_loop_fallback", "correction"}
				} else {
					intent, trace, groundingContext = s.interpretWithContextFallback(ctx, readQ, userID, convID, text)
					trace = append([]string{"tool_loop_fallback"}, trace...)
				}
			} else if corr.match {
				trace = []string{"correction"}
			} else {
				intent, trace, groundingContext = s.interpretWithContextFallback(ctx, readQ, userID, convID, text)
			}
		case corr.match:
			trace = []string{"correction"}
		default:
			intent, trace, groundingContext = s.interpretWithContextFallback(ctx, readQ, userID, convID, text)
		}
	} else if corr.match {
		trace = []string{"correction"}
	}

	var out AssistantResponse
	execWrite := func(txQ *generated.Queries) error {
		var conversation generated.AssistantConversation
		if preConv != nil {
			conversation = *preConv
		} else {
			c, err := s.ensureConversation(ctx, txQ, userID, in.ConversationID, text)
			if err != nil {
				return err
			}
			conversation = c
		}

		if _, err := txQ.CreateAssistantMessage(ctx, generated.CreateAssistantMessageParams{
			ConversationID: conversation.ID,
			UserID:         pgUUIDValue(userID),
			Role:           "user",
			Content:        &text,
		}); err != nil {
			return mapDBError(err)
		}

		var (
			reply string
			card  Card
			err   error
		)
		if toolHandled {
			reply, card = toolReply, toolCard
		} else if corr.match {
			reply, card, err = s.applyCorrection(ctx, txQ, userID, corr)
		} else {
			draftReply, draftCard, handled, draftErr := s.tryResolveDraft(ctx, txQ, userID, conversation.ID, text, in.Source, wc)
			if handled {
				reply, card, err = draftReply, draftCard, draftErr
				if err == nil {
					trace = append(trace, "draft_resolved")
				}
			} else {
				if draftPending {
					intent, trace, groundingContext = s.interpretWithContextFallback(ctx, txQ, userID, conversation.ID, text)
				}
				reply, card, err = s.routeIntent(ctx, txQ, userID, conversation.ID, text, intent, in.Source, wc, groundingContext)
			}
		}
		if err != nil {
			var domain *Error
			if errors.As(err, &domain) {
				card = Card{
					Type:  "error",
					Title: "Belum bisa diproses",
					Body:  domain.Message,
				}
				reply = domain.Message
			} else {
				return err
			}
		}

		cardJSON, err := json.Marshal(card)
		if err != nil {
			return err
		}
		var traceJSON []byte
		if toolHandled && len(toolMessages) > 0 {
			traceJSON, err = encodePersistedToolTurn(trace, toolMessages)
		} else {
			traceJSON, err = json.Marshal(trace)
		}
		if err != nil {
			return err
		}
		message, err := txQ.CreateAssistantMessage(ctx, generated.CreateAssistantMessageParams{
			ConversationID: conversation.ID,
			UserID:         pgUUIDValue(userID),
			Role:           "assistant",
			Content:        &reply,
			ToolCalls:      traceJSON,
			Card:           cardJSON,
		})
		if err != nil {
			return mapDBError(err)
		}
		if err := txQ.TouchConversation(ctx, generated.TouchConversationParams{
			ID:     conversation.ID,
			UserID: pgUUIDValue(userID),
		}); err != nil {
			return mapDBError(err)
		}

		out = AssistantResponse{
			ConversationID: uuidString(conversation.ID),
			MessageID:      uuidString(message.ID),
			Reply:          reply,
			Card:           card,
			ToolTrace:      trace,
		}
		return nil
	}

	if s.canRunConcurrentReads(q) {
		if err := s.WithTx(ctx, execWrite); err != nil {
			return AssistantResponse{}, err
		}
		return out, nil
	}
	if err := execWrite(q); err != nil {
		return AssistantResponse{}, err
	}
	return out, nil
}

func (s *Service) ensureConversation(ctx context.Context, q *generated.Queries, userID uuid.UUID, id, text string) (generated.AssistantConversation, error) {
	if strings.TrimSpace(id) != "" {
		conversationID, err := parseUUID(id)
		if err != nil {
			return generated.AssistantConversation{}, err
		}
		conversation, err := q.GetConversationForUser(ctx, generated.GetConversationForUserParams{
			ID:     pgUUIDValue(conversationID),
			UserID: pgUUIDValue(userID),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return generated.AssistantConversation{}, NotFound("Percakapan")
		}
		if err != nil {
			return generated.AssistantConversation{}, mapDBError(err)
		}
		return conversation, nil
	}

	title := firstLine(text, 60)
	return q.CreateConversation(ctx, generated.CreateConversationParams{
		UserID: pgUUIDValue(userID),
		Title:  &title,
	})
}

// financialContext merangkum angka nyata dari backend secara paralel untuk
// grounding jawaban konsultasi saat AI aktif; kegagalan query tidak
// menggagalkan pesan dan konteks dikosongkan sesuai Ai_intent.md §11.
func (s *Service) financialContext(ctx context.Context, q *generated.Queries, userID uuid.UUID) string {
	var (
		dash      DashboardDTO
		dashOK    bool
		todayPer  PeriodDTO
		todaySum  SummaryDTO
		todayOK   bool
		comp      SpendingComparisonDTO
		compOK    bool
		unusual   UnusualSpendingDTO
		unusualOK bool
		invs      []InvoiceDTO
		invsOK    bool
		fc        CashFlowForecastDTO
		fcOK      bool
		goals     []SavingsGoalDTO
		goalsOK   bool
	)

	_ = s.runParallel(ctx, q,
		func(gctx context.Context) error {
			if d, err := s.Dashboard(gctx, q, userID, "this_month"); err == nil {
				dash, dashOK = d, true
			}
			return nil
		},
		func(gctx context.Context) error {
			if p, sum, err := s.periodSummary(gctx, q, userID, "today"); err == nil {
				todayPer, todaySum, todayOK = p, sum, true
			}
			return nil
		},
		func(gctx context.Context) error {
			if c, err := s.SpendingComparison(gctx, q, userID, "this_month"); err == nil {
				comp, compOK = c, true
			}
			return nil
		},
		func(gctx context.Context) error {
			if u, err := s.UnusualSpending(gctx, q, userID, "this_month", ""); err == nil {
				unusual, unusualOK = u, true
			}
			return nil
		},
		func(gctx context.Context) error {
			if list, err := s.ListInvoices(gctx, q, userID, ListInvoicesInput{Status: "unpaid", Limit: 50}); err == nil {
				invs, invsOK = list, true
			}
			return nil
		},
		func(gctx context.Context) error {
			if f, err := s.CashFlowForecast(gctx, q, userID); err == nil {
				fc, fcOK = f, true
			}
			return nil
		},
		func(gctx context.Context) error {
			if g, err := s.ListSavingsGoals(gctx, q, userID); err == nil {
				goals, goalsOK = g, true
			}
			return nil
		},
	)
	if !dashOK {
		return ""
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Periode %s: pemasukan Rp%s, pengeluaran Rp%s, net Rp%s.",
		dash.Period.Label,
		formatRupiahPlain(dash.Summary.Income),
		formatRupiahPlain(dash.Summary.Expense),
		formatRupiahPlain(dash.Summary.Net),
	)
	if dash.Summary.Income > 0 {
		fmt.Fprintf(&b, " Rasio pengeluaran %.0f%% dari pemasukan.", float64(dash.Summary.Expense)/float64(dash.Summary.Income)*100)
	}
	if len(dash.TopCategories) > 0 {
		limit := min(3, len(dash.TopCategories))
		tops := make([]string, 0, limit)
		for _, c := range dash.TopCategories[:limit] {
			tops = append(tops, fmt.Sprintf("%s Rp%s (%.0f%%)", c.Name, formatRupiahPlain(c.Total), c.Percent*100))
		}
		fmt.Fprintf(&b, " Kategori pengeluaran teratas: %s.", strings.Join(tops, ", "))
	}
	if len(dash.MonthlyTrend) > 0 {
		start := max(0, len(dash.MonthlyTrend)-3)
		pts := make([]string, 0, len(dash.MonthlyTrend)-start)
		for _, p := range dash.MonthlyTrend[start:] {
			pts = append(pts, fmt.Sprintf("%s masuk Rp%s/keluar Rp%s", p.Month, formatRupiahPlain(p.Income), formatRupiahPlain(p.Expense)))
		}
		fmt.Fprintf(&b, " Tren bulanan terakhir: %s.", strings.Join(pts, "; "))
	}
	if len(dash.Accounts) > 0 {
		var balTotal int64
		accParts := make([]string, 0, len(dash.Accounts))
		for _, acc := range dash.Accounts {
			balTotal += acc.Balance
			accParts = append(accParts, fmt.Sprintf("%s Rp%s", acc.Name, formatRupiahPlain(acc.Balance)))
		}
		fmt.Fprintf(&b, " Total saldo Rp%s (%s).", formatRupiahPlain(balTotal), strings.Join(accParts, ", "))
	}
	if todayOK {
		fmt.Fprintf(&b, " Hari ini (%s): pemasukan Rp%s, pengeluaran Rp%s.",
			todayPer.Label,
			formatRupiahPlain(todaySum.Income),
			formatRupiahPlain(todaySum.Expense),
		)
	}
	if dash.Budget != nil {
		fmt.Fprintf(&b, " Budget %s: batas Rp%s, terpakai Rp%s, sisa Rp%s (%.0f%% terpakai).",
			dash.Period.Label,
			formatRupiahPlain(dash.Budget.OverallLimit),
			formatRupiahPlain(dash.Budget.Spent),
			formatRupiahPlain(dash.Budget.OverallLimit-dash.Budget.Spent),
			float64(dash.Budget.Spent)/float64(dash.Budget.OverallLimit)*100,
		)
		var exceeded, warnings []string
		for _, cat := range dash.Budget.Categories {
			switch cat.Status {
			case "exceeded":
				exceeded = append(exceeded, fmt.Sprintf("%s lebih Rp%s", cat.Name, formatRupiahPlain(cat.Spent-cat.Limit)))
			case "warning":
				warnings = append(warnings, fmt.Sprintf("%s %.0f%%", cat.Name, cat.Percent*100))
			}
		}
		if len(exceeded) > 0 {
			fmt.Fprintf(&b, " Kategori melebihi budget: %s.", strings.Join(exceeded, ", "))
		}
		if len(warnings) > 0 {
			fmt.Fprintf(&b, " Kategori mendekati batas: %s.", strings.Join(warnings, ", "))
		}
	}
	if compOK {
		fmt.Fprintf(&b, " Pembanding %s: pengeluaran Rp%s (selisih Rp%s).",
			comp.Previous.Label,
			formatRupiahPlain(comp.Prior.Expense),
			formatRupiahPlain(comp.Delta.Expense),
		)
		var movers []string
		for _, c := range comp.Categories {
			if c.Delta > 0 && len(movers) < 3 {
				movers = append(movers, fmt.Sprintf("%s +Rp%s", c.Name, formatRupiahPlain(c.Delta)))
			}
		}
		if len(movers) > 0 {
			fmt.Fprintf(&b, " Kenaikan kategori: %s.", strings.Join(movers, ", "))
		}
	}
	if unusualOK && unusual.SufficientData && len(unusual.Findings) > 0 {
		var uNames []string
		for _, f := range unusual.Findings {
			uNames = append(uNames, fmt.Sprintf("%s (Rp%s vs median Rp%s)", f.CategoryName, formatRupiahPlain(f.CurrentAmount), formatRupiahPlain(f.BaselineMedian)))
		}
		fmt.Fprintf(&b, " Anomali pengeluaran: %s.", strings.Join(uNames, ", "))
	}
	if invsOK && len(invs) > 0 {
		var paySum, recSum int64
		var payCount, recCount, overdueCount int
		for _, inv := range invs {
			if inv.Direction == "payable" {
				payCount++
				paySum += inv.Amount
			} else {
				recCount++
				recSum += inv.Amount
			}
			if inv.IsOverdue {
				overdueCount++
			}
		}
		fmt.Fprintf(&b, " Invoice belum dibayar: %d tagihan bayar (Rp%s), %d invoice klien (Rp%s), %d lewat jatuh tempo.",
			payCount, formatRupiahPlain(paySum), recCount, formatRupiahPlain(recSum), overdueCount)
	}
	if fcOK {
		fmt.Fprintf(&b, " Estimasi cash flow %s: masuk Rp%s, keluar Rp%s, net Rp%s (basis %d bulan).",
			fc.Period.Label,
			formatRupiahPlain(fc.EstimatedIncome),
			formatRupiahPlain(fc.EstimatedExpense),
			formatRupiahPlain(fc.EstimatedNet),
			fc.MonthsAnalyzed,
		)
	}
	if goalsOK && len(goals) > 0 {
		var saved, target int64
		for _, g := range goals {
			saved += g.Saved
			target += g.TargetAmount
		}
		fmt.Fprintf(&b, " Tabungan: %d target, terkumpul Rp%s dari Rp%s.",
			len(goals), formatRupiahPlain(saved), formatRupiahPlain(target))
	}
	return b.String()
}

func (s *Service) interpretWithContextFallback(ctx context.Context, q *generated.Queries, userID uuid.UUID, conversationID pgtype.UUID, text string) (ai.Intent, []string, string) {
	useFinancialContext := needsFinancialContext(text)
	intent, trace, groundingContext := s.interpret(ctx, q, userID, conversationID, text, useFinancialContext)
	if !useFinancialContext && intentNeedsFinancialContext(intent.Kind) {
		retryIntent, retryTrace, retryGrounding := s.interpret(ctx, q, userID, conversationID, text, true)
		trace = append(trace, retryTrace...)
		return retryIntent, trace, retryGrounding
	}
	return intent, trace, groundingContext
}

func needsFinancialContext(text string) bool {
	if heuristicIntent(text, time.Now()).Kind != "create_transaction" {
		return true
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "?") {
		return true
	}
	for _, word := range strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		switch word {
		case "apakah", "gimana", "bagaimana", "kenapa", "mengapa", "berapa":
			return true
		}
	}
	return false
}

func intentNeedsFinancialContext(kind string) bool {
	switch kind {
	case "consultation", "spending_summary", "spending_comparison", "budget_status",
		"largest_transactions", "unusual_spending", "unpaid_invoices", "cash_flow_forecast",
		"balance", "delete_transaction":
		return true
	default:
		return false
	}
}

func (s *Service) interpret(ctx context.Context, q *generated.Queries, userID uuid.UUID, conversationID pgtype.UUID, text string, includeFinancialContext bool) (ai.Intent, []string, string) {
	trace := []string{"intent"}
	if s.AI == nil || !s.AI.Available() {
		return heuristicIntent(text, s.Now()), trace, ""
	}

	var (
		categories       []CategoryDTO
		accounts         []AccountDTO
		financialContext string
		history          []ai.HistoryEntry
		loc              = period.Location("")
	)
	_ = s.runParallel(ctx, q,
		func(gctx context.Context) error {
			loc = s.location(gctx, q, userID)
			return nil
		},
		func(gctx context.Context) error {
			categories, _ = s.ListCategories(gctx, q, userID, "")
			return nil
		},
		func(gctx context.Context) error {
			accounts, _ = s.ListAccounts(gctx, q, userID)
			return nil
		},
		func(gctx context.Context) error {
			if includeFinancialContext {
				financialContext = s.financialContext(gctx, q, userID)
			}
			return nil
		},
		func(gctx context.Context) error {
			if conversationID.Valid {
				history = s.threadHistory(gctx, q, userID, conversationID, text)
			}
			return nil
		},
	)

	categoryNames := make([]string, 0, len(categories))
	for _, c := range categories {
		categoryNames = append(categoryNames, c.Name)
	}
	accountNames := make([]string, 0, len(accounts))
	for _, a := range accounts {
		accountNames = append(accountNames, a.Name)
	}

	aiCtx, cancel := context.WithTimeout(ctx, s.Cfg.AITimeout)
	defer cancel()
	intent, err := s.AI.ExtractIntent(aiCtx, text, ai.Context{
		Categories: categoryNames,
		Accounts:   accountNames,
		Today:      s.Now().In(loc),
		Timezone:   loc.String(),
		Financial:  financialContext,
		History:    history,
	})
	if err == nil {
		trace = append(trace, "ai")
		return intent, trace, consultationGroundingContext(financialContext, history)
	}
	trace = append(trace, "ai_fallback")
	return heuristicIntent(text, s.Now().In(loc)), trace, ""
}

func consultationGroundingContext(financial string, history []ai.HistoryEntry) string {
	parts := []string{financial}
	for _, entry := range history {
		stats := strings.TrimSpace(entry.Stats)
		if stats == "" {
			continue
		}
		if runes := []rune(stats); len(runes) > 500 {
			stats = string(runes[:500]) + " ..."
		}
		parts = append(parts, stats)
	}
	return strings.Join(parts, "\n")
}

// threadHistory is the context memory of one thread: the last few persisted
// messages so the model can resolve references like "yang tadi". HandleMessage
// normally interprets before persisting the current message, but a draft
// fallback can interpret after it was appended; a matching final row is dropped.
// Gagal query -> riwayat dikosongkan, pesan tetap diproses. Angka tidak pernah
// diambil dari riwayat.
func (s *Service) threadHistory(ctx context.Context, q *generated.Queries, userID uuid.UUID, conversationID pgtype.UUID, current string) []ai.HistoryEntry {
	rows, err := q.ListAssistantMessages(ctx, generated.ListAssistantMessagesParams{
		ConversationID: conversationID,
		UserID:         pgUUIDValue(userID),
	})
	if err != nil || len(rows) == 0 {
		return nil
	}
	if last := rows[len(rows)-1]; last.Role == "user" && last.Content != nil &&
		strings.TrimSpace(*last.Content) == strings.TrimSpace(current) {
		rows = rows[:len(rows)-1]
	}
	const maxEntries = 6
	if len(rows) > maxEntries {
		rows = rows[len(rows)-maxEntries:]
	}
	history := make([]ai.HistoryEntry, 0, len(rows))
	for _, row := range rows {
		if row.Role == "tool" || row.Content == nil || strings.TrimSpace(*row.Content) == "" {
			continue
		}
		entry := ai.HistoryEntry{
			Role: row.Role,
			Text: strings.TrimSpace(*row.Content),
		}
		if row.Role == "assistant" {
			entry.Stats = cardStatsDigest(row.Card)
		}
		history = append(history, entry)
	}
	return history
}

func resolveQueryPeriod(text, intentKind, modelPeriod string, now time.Time, loc *time.Location) (periodKey string, ambiguous bool) {
	if loc == nil {
		loc = period.Location("")
	}
	phrase := period.ParseDatePhrase(text, now, loc)
	switch intentKind {
	case "spending_summary", "largest_transactions", "search":
		if phrase.Status == period.PhraseAmbiguous {
			return "", true
		}
		if phrase.Status == period.PhraseMatched {
			return phrase.Range.PeriodKey(), false
		}
	case "delete_transaction":
		if phrase.Status == period.PhraseMatched {
			return phrase.Range.PeriodKey(), false
		}
	}
	if trimmed := strings.TrimSpace(modelPeriod); trimmed != "" {
		return trimmed, false
	}
	key, _ := detectPeriodPhraseAt(text, now, loc)
	return key, false
}

func (s *Service) routeIntent(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	conversationID pgtype.UUID,
	text string,
	intent ai.Intent,
	source string,
	wc WriteContext,
	groundingContext string,
) (string, Card, error) {
	readQ := s.poolOr(q)
	now := s.Now()
	loc := s.location(ctx, readQ, userID)
	periodRaw, ambiguousPeriod := resolveQueryPeriod(text, intent.Kind, intent.Period, now, loc)
	if ambiguousPeriod {
		msg := "Frasa tanggal pada pertanyaanmu masih ambigu. Bisa sebutkan tanggal atau rentang tanggal pastinya?"
		return msg, Card{
			Type:          "clarification",
			Title:         "Periode belum jelas",
			Body:          msg,
			MissingFields: []string{"period"},
			NeedsReply:    true,
		}, nil
	}

	switch intent.Kind {
	case "create_transaction":
		return s.handleCreate(ctx, q, userID, conversationID, text, intent, source, wc)
	case "spending_summary":
		dashboard, err := s.Dashboard(ctx, readQ, userID, periodRaw)
		if err != nil {
			return "", Card{}, err
		}
		return formatSpendingSummaryReply(dashboard), Card{
			Type:       "financial_summary",
			Title:      "Ringkasan " + dashboard.Period.Label,
			Summary:    &dashboard.Summary,
			Period:     &dashboard.Period,
			Categories: dashboard.TopCategories,
			Trend:      dashboard.MonthlyTrend,
		}, nil
	case "spending_comparison":
		return s.handleSpendingComparison(ctx, readQ, userID, periodRaw)
	case "unpaid_invoices":
		return s.handleUnpaidInvoices(ctx, readQ, userID, text, intent)
	case "cash_flow_forecast":
		return s.handleCashFlowForecast(ctx, readQ, userID)
	case "largest_transactions":
		largest, err := s.LargestTransactions(ctx, readQ, userID, periodRaw, intent.Type, "", 5)
		if err != nil {
			return "", Card{}, err
		}
		return formatLargestTransactionsReply(largest), Card{
			Type:   "largest_transaction",
			Title:  "Transaksi terbesar",
			Period: &largest.Period,
			Items:  largest.Items,
		}, nil
	case "unusual_spending":
		unusual, err := s.UnusualSpending(ctx, readQ, userID, periodRaw, "")
		if err != nil {
			return "", Card{}, err
		}
		return formatUnusualSpendingReply(unusual), Card{
			Type:    "unusual_spending",
			Title:   "Pengeluaran tidak biasa",
			Body:    "Analisis anomali pengeluaran pada " + unusual.Period.Label + ".",
			Period:  &unusual.Period,
			Unusual: &unusual,
		}, nil
	case "search":
		queryText := intent.Query
		if queryText == "" {
			queryText = text
		}
		var periodOverride, periodLabel string
		if phrase := period.ParseDatePhrase(text, now, loc); phrase.Status == period.PhraseMatched {
			periodOverride = periodRaw
			periodLabel = phrase.Label
		}
		result, err := s.searchTransactionsWithPeriod(ctx, readQ, userID, queryText, periodOverride, periodLabel, 10)
		if err != nil {
			return "", Card{}, err
		}
		return formatSearchReply(result), Card{
			Type:  "historical_search",
			Title: "Hasil pencarian",
			Body:  result.Filters.Interpreted,
			Items: result.Items,
		}, nil
	case "budget_status":
		return s.handleBudgetStatus(ctx, readQ, userID, periodRaw)
	case "weekly_spending_advice":
		return s.handleWeeklySpendingAdvice(ctx, readQ, userID)
	case "proposal":
		return s.handleBudgetProposal(ctx, q, userID, text, intent, periodRaw, wc)
	case "balance":
		return s.handleBalance(ctx, readQ, userID)
	case "delete_transaction":
		return s.handleDelete(ctx, q, userID, text, intent, periodRaw)
	case "consultation":
		// Jawaban grounding-nya dibangun model dari konteks finansial backend;
		// kosong berarti model tidak yakin — jatuh ke jawaban kapabilitas.
		if answer := strings.TrimSpace(intent.Answer); answer != "" {
			if hasUngroundedRupiah(answer, groundingContext) {
				reply := "Aku tidak bisa memastikan angka itu dari data backend. Coba minta ringkasan periode tertentu."
				return reply, Card{
					Type:  "recommendation",
					Title: "Angka belum terverifikasi",
					Body:  reply,
				}, nil
			}
			// Simpan snapshot ringkasan ke kartu internal sebagai konteks statistik.
			if intent.WithCard {
				if dashboard, err := s.Dashboard(ctx, readQ, userID, periodRaw); err == nil {
					return answer, Card{
						Type:       "financial_summary",
						Title:      "Ringkasan " + dashboard.Period.Label,
						Summary:    &dashboard.Summary,
						Period:     &dashboard.Period,
						Categories: dashboard.TopCategories,
						Trend:      dashboard.MonthlyTrend,
					}, nil
				}
			}
			return answer, Card{}, nil
		}
		fallthrough
	default:
		lower := strings.ToLower(text)
		if strings.Contains(lower, "mutasi") || strings.Contains(lower, "rekonsiliasi") {
			msg := "FISCA belum mendukung impor atau pencocokan otomatis dengan mutasi bank. Kamu bisa mengecek daftar transaksi yang sudah dicatat di halaman Riwayat."
			return msg, Card{
				Type:  "recommendation",
				Title: "Mutasi bank belum tersedia",
				Body:  msg,
			}, nil
		}
		return "Aku bisa mencatat transaksi, menampilkan ringkasan, membandingkan pengeluaran, mengecek budget, mengecek invoice belum dibayar, dan memperkirakan cash flow bulan depan. Contoh: \"catat makan siang 25rb\".",
			Card{
				Type:  "recommendation",
				Title: "Mau mulai dari mana?",
				Body:  "Coba tulis: catat kopi 18rb, mengapa pengeluaran bulan ini meningkat, invoice mana yang belum dibayar, atau estimasi cash flow bulan depan.",
			}, nil
	}
}

func (s *Service) handleSpendingComparison(ctx context.Context, q *generated.Queries, userID uuid.UUID, periodRaw string) (string, Card, error) {
	var (
		comp    SpendingComparisonDTO
		largest LargestTransactionsDTO
	)
	if err := s.runParallel(ctx, q,
		func(gctx context.Context) error {
			var err error
			comp, err = s.SpendingComparison(gctx, q, userID, periodRaw)
			return err
		},
		func(gctx context.Context) error {
			var err error
			largest, err = s.LargestTransactions(gctx, q, userID, periodRaw, "expense", "", 5)
			return err
		},
	); err != nil {
		return "", Card{}, err
	}

	var b strings.Builder
	switch {
	case comp.Current.Expense == 0 && comp.Prior.Expense == 0:
		fmt.Fprintf(&b, "Belum ada pengeluaran tercatat pada %s maupun %s, jadi belum ada perubahan yang bisa dibandingkan.",
			comp.Period.Label, comp.Previous.Label)
	case comp.Prior.Expense == 0 && comp.Current.Expense > 0:
		fmt.Fprintf(&b, "Pengeluaran pada %s tercatat Rp%s, sedangkan %s belum memiliki catatan pengeluaran.",
			comp.Period.Label, formatRupiahPlain(comp.Current.Expense), comp.Previous.Label)
	case comp.Delta.Expense > 0:
		pct := float64(comp.Delta.Expense) / float64(comp.Prior.Expense) * 100
		fmt.Fprintf(&b, "Pengeluaran %s naik Rp%s (+%.0f%%) dibanding %s, dari Rp%s menjadi Rp%s.",
			comp.Period.Label,
			formatRupiahPlain(comp.Delta.Expense),
			pct,
			comp.Previous.Label,
			formatRupiahPlain(comp.Prior.Expense),
			formatRupiahPlain(comp.Current.Expense),
		)
	case comp.Delta.Expense < 0:
		pct := float64(-comp.Delta.Expense) / float64(comp.Prior.Expense) * 100
		fmt.Fprintf(&b, "Pengeluaran %s justru turun Rp%s (-%.0f%%) dibanding %s, dari Rp%s menjadi Rp%s.",
			comp.Period.Label,
			formatRupiahPlain(-comp.Delta.Expense),
			pct,
			comp.Previous.Label,
			formatRupiahPlain(comp.Prior.Expense),
			formatRupiahPlain(comp.Current.Expense),
		)
	default:
		fmt.Fprintf(&b, "Pengeluaran %s sama dengan %s sebesar Rp%s.",
			comp.Period.Label, comp.Previous.Label, formatRupiahPlain(comp.Current.Expense))
	}

	drivers := make([]CategoryDeltaDTO, 0, len(comp.Categories))
	for _, cat := range comp.Categories {
		if cat.Delta > 0 {
			drivers = append(drivers, cat)
		}
	}
	sort.Slice(drivers, func(i, j int) bool { return drivers[i].Delta > drivers[j].Delta })

	if len(drivers) > 0 {
		b.WriteString("\n\nKategori pemicu kenaikan terbesar:")
		limit := min(4, len(drivers))
		for _, d := range drivers[:limit] {
			if d.Previous == 0 {
				fmt.Fprintf(&b, "\n- **%s**: Rp%s (baru tercatat pada periode ini)", d.Name, formatRupiahPlain(d.Current))
			} else {
				fmt.Fprintf(&b, "\n- **%s**: naik Rp%s (Rp%s menjadi Rp%s)",
					d.Name, formatRupiahPlain(d.Delta), formatRupiahPlain(d.Previous), formatRupiahPlain(d.Current))
			}
		}
	} else if len(comp.Categories) > 0 && comp.Current.Expense > 0 {
		b.WriteString("\n\nKategori pengeluaran terbesar periode ini:")
		limit := min(3, len(comp.Categories))
		for _, c := range comp.Categories[:limit] {
			if c.Current > 0 {
				fmt.Fprintf(&b, "\n- **%s**: Rp%s", c.Name, formatRupiahPlain(c.Current))
			}
		}
	}

	if len(largest.Items) > 0 {
		top := largest.Items[0]
		fmt.Fprintf(&b, "\n\nTransaksi pengeluaran terbesar: **%s** sebesar Rp%s.",
			top.Description, formatRupiahPlain(top.Amount))
	}

	return b.String(), Card{
		Type:       "spending_comparison",
		Title:      "Perbandingan pengeluaran",
		Body:       fmt.Sprintf("%s dibanding %s.", comp.Period.Label, comp.Previous.Label),
		Period:     &comp.Period,
		Summary:    &comp.Current,
		Comparison: &comp,
		Items:      largest.Items,
	}, nil
}

func (s *Service) handleUnpaidInvoices(ctx context.Context, q *generated.Queries, userID uuid.UUID, text string, intent ai.Intent) (string, Card, error) {
	direction := ""
	switch strings.TrimSpace(intent.Type) {
	case "payable", "receivable":
		direction = strings.TrimSpace(intent.Type)
	default:
		lower := strings.ToLower(text)
		hasClient := containsAny(lower, "klien", "piutang", "customer", "pelanggan", "keluar", "receivable")
		hasBill := containsAny(lower, "tagihan saya", "harus dibayar", "payable", "vendor")
		if hasClient && !hasBill {
			direction = "receivable"
		} else if hasBill && !hasClient {
			direction = "payable"
		}
	}

	items, err := s.ListInvoices(ctx, q, userID, ListInvoicesInput{
		Direction: direction,
		Status:    "unpaid",
		Limit:     50,
	})
	if err != nil {
		return "", Card{}, err
	}
	if len(items) == 0 {
		msg := "Tidak ada invoice atau tagihan yang belum dibayar saat ini."
		return msg, Card{
			Type:     "invoice_list",
			Title:    "Invoice belum dibayar",
			Body:     msg,
			Currency: "IDR",
			Invoices: []InvoiceDTO{},
		}, nil
	}

	var payCount, recCount, overdueCount int
	var payTotal, recTotal int64
	for _, inv := range items {
		if inv.Direction == "payable" {
			payCount++
			payTotal += inv.Amount
		} else {
			recCount++
			recTotal += inv.Amount
		}
		if inv.IsOverdue {
			overdueCount++
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Ada %d invoice belum dibayar (total Rp%s).",
		len(items), formatRupiahPlain(payTotal+recTotal))
	if payCount > 0 {
		fmt.Fprintf(&b, " Tagihan harus dibayar: %d (Rp%s).", payCount, formatRupiahPlain(payTotal))
	}
	if recCount > 0 {
		fmt.Fprintf(&b, " Invoice ke klien: %d (Rp%s).", recCount, formatRupiahPlain(recTotal))
	}
	if overdueCount > 0 {
		fmt.Fprintf(&b, " %d di antaranya sudah lewat jatuh tempo.", overdueCount)
	}

	limit := min(8, len(items))
	for _, inv := range items[:limit] {
		dirLabel := "Tagihan"
		if inv.Direction == "receivable" {
			dirLabel = "Piutang"
		}
		dueNote := "jatuh tempo " + inv.DueDate
		switch {
		case inv.DaysUntilDue < 0:
			dueNote = fmt.Sprintf("lewat %d hari (%s)", -inv.DaysUntilDue, inv.DueDate)
		case inv.DaysUntilDue == 0:
			dueNote = "jatuh tempo hari ini"
		}
		fmt.Fprintf(&b, "\n- **%s** (%s, %s): Rp%s, %s",
			inv.Counterparty, inv.Description, dirLabel, formatRupiahPlain(inv.Amount), dueNote)
	}
	if len(items) > limit {
		fmt.Fprintf(&b, "\n\nMenampilkan %d dari %d invoice. Kelola atau tandai lunas di halaman Tagihan & Invoice.", limit, len(items))
	} else {
		b.WriteString("\n\nUntuk mencatat pelunasan, buka halaman Tagihan & Invoice.")
	}

	return b.String(), Card{
		Type:     "invoice_list",
		Title:    "Invoice belum dibayar",
		Body:     fmt.Sprintf("%d belum lunas (%d lewat jatuh tempo).", len(items), overdueCount),
		Amount:   payTotal + recTotal,
		Currency: "IDR",
		Invoices: items,
	}, nil
}

func (s *Service) handleCashFlowForecast(ctx context.Context, q *generated.Queries, userID uuid.UUID) (string, Card, error) {
	fc, err := s.CashFlowForecast(ctx, q, userID)
	if err != nil {
		return "", Card{}, err
	}

	var b strings.Builder
	netLabel := "surplus Rp" + formatRupiahPlain(fc.EstimatedNet)
	if fc.EstimatedNet < 0 {
		netLabel = "defisit Rp" + formatRupiahPlain(-fc.EstimatedNet)
	}
	fmt.Fprintf(&b, "Estimasi cash flow %s: pemasukan Rp%s, pengeluaran Rp%s, perkiraan %s.",
		fc.Period.Label,
		formatRupiahPlain(fc.EstimatedIncome),
		formatRupiahPlain(fc.EstimatedExpense),
		netLabel,
	)

	if fc.MonthsAnalyzed > 0 {
		fmt.Fprintf(&b, "\n\n- **Rata-rata historis (%d bulan)**: masuk Rp%s, keluar Rp%s per bulan",
			fc.MonthsAnalyzed, formatRupiahPlain(fc.BaselineIncome), formatRupiahPlain(fc.BaselineExpense))
	} else {
		b.WriteString("\n\n- **Rata-rata historis**: belum ada transaksi pemasukan atau pengeluaran yang bisa dijadikan acuan")
	}
	if fc.ScheduledReceivables > 0 || fc.ScheduledPayables > 0 {
		fmt.Fprintf(&b, "\n- **Invoice jatuh tempo %s**: tagihan masuk Rp%s, invoice klien Rp%s",
			fc.Period.Label, formatRupiahPlain(fc.ScheduledPayables), formatRupiahPlain(fc.ScheduledReceivables))
	}
	if fc.OverduePayables > 0 || fc.OverdueReceivables > 0 {
		fmt.Fprintf(&b, "\n- **Invoice lewat jatuh tempo**: tagihan Rp%s, piutang klien Rp%s",
			formatRupiahPlain(fc.OverduePayables), formatRupiahPlain(fc.OverdueReceivables))
	}
	if len(fc.Assumptions) > 0 {
		fmt.Fprintf(&b, "\n\nDasar hitungan: %s", fc.Assumptions[0])
	}
	if len(fc.Limitations) > 0 {
		fmt.Fprintf(&b, "\n\nCatatan: %s", fc.Limitations[0])
	}

	summary := SummaryDTO{
		Income:  fc.EstimatedIncome,
		Expense: fc.EstimatedExpense,
		Net:     fc.EstimatedNet,
	}
	return b.String(), Card{
		Type:     "cash_flow_forecast",
		Title:    "Estimasi cash flow " + fc.Period.Label,
		Body:     fmt.Sprintf("Berdasarkan %d bulan data dan invoice jatuh tempo %s.", fc.MonthsAnalyzed, fc.Period.Label),
		Period:   &fc.Period,
		Summary:  &summary,
		Forecast: &fc,
	}, nil
}

func (s *Service) handleBudgetStatus(ctx context.Context, q *generated.Queries, userID uuid.UUID, periodRaw string) (string, Card, error) {
	r, err := s.resolvePeriod(ctx, q, userID, periodRaw)
	if err != nil {
		return "", Card{}, err
	}
	var (
		budget    *BudgetDTO
		breakdown []CategorySpendDTO
	)
	if err := s.runParallel(ctx, q,
		func(gctx context.Context) error {
			var err error
			budget, err = s.budgetForPeriod(gctx, q, userID, r)
			return err
		},
		func(gctx context.Context) error {
			var err error
			breakdown, err = s.categoryBreakdown(gctx, q, userID, r)
			return err
		},
	); err != nil {
		return "", Card{}, err
	}
	if budget == nil {
		return "Kamu belum punya budget untuk " + r.Label + ". Aku bisa bantu sarankan nominalnya.",
			Card{Type: "recommendation", Title: "Belum ada budget", Body: "Buat budget bulanan agar aku bisa memantau pengeluaranmu."}, nil
	}
	allocated := make(map[string]struct{}, len(budget.Categories))
	var exceeded, warnings []BudgetCategoryStatus
	for _, cat := range budget.Categories {
		allocated[cat.CategoryID] = struct{}{}
		switch cat.Status {
		case "exceeded":
			exceeded = append(exceeded, cat)
		case "warning":
			warnings = append(warnings, cat)
		}
	}

	var unbudgeted []CategorySpendDTO
	if len(budget.Categories) > 0 || budget.Remaining < 0 {
		for _, spend := range breakdown {
			if spend.Total <= 0 {
				continue
			}
			if spend.CategoryID == nil {
				unbudgeted = append(unbudgeted, spend)
				continue
			}
			if _, ok := allocated[*spend.CategoryID]; !ok {
				unbudgeted = append(unbudgeted, spend)
			}
		}
	}

	offBudgetItems := make([]TransactionDTO, 0, 5)
	addCategoryItems := func(catID string) {
		if len(offBudgetItems) >= 5 {
			return
		}
		if res, txErr := s.LargestTransactions(ctx, q, userID, periodRaw, "expense", catID, 3); txErr == nil {
			for _, tx := range res.Items {
				if len(offBudgetItems) >= 5 {
					break
				}
				offBudgetItems = append(offBudgetItems, tx)
			}
		}
	}
	for _, cat := range exceeded {
		addCategoryItems(cat.CategoryID)
	}
	if len(budget.Categories) > 0 {
		for _, cat := range unbudgeted {
			if cat.CategoryID != nil {
				addCategoryItems(*cat.CategoryID)
			}
		}
	}
	if len(offBudgetItems) == 0 && budget.Remaining < 0 {
		if res, txErr := s.LargestTransactions(ctx, q, userID, periodRaw, "expense", "", 5); txErr == nil {
			offBudgetItems = res.Items
		}
	}

	var b strings.Builder
	switch {
	case len(exceeded) > 0:
		fmt.Fprintf(&b, "Pada %s ada %d kategori yang melebihi anggaran (total terpakai Rp%s dari batas Rp%s):",
			r.Label, len(exceeded), formatRupiahPlain(budget.Spent), formatRupiahPlain(budget.OverallLimit))
		for _, cat := range exceeded {
			fmt.Fprintf(&b, "\n- **%s**: terpakai Rp%s dari batas Rp%s (lebih Rp%s)",
				cat.Name, formatRupiahPlain(cat.Spent), formatRupiahPlain(cat.Limit), formatRupiahPlain(cat.Spent-cat.Limit))
		}
	case budget.Remaining < 0:
		fmt.Fprintf(&b, "Budget keseluruhan %s terlampaui sebesar Rp%s (terpakai Rp%s dari batas Rp%s).",
			r.Label, formatRupiahPlain(-budget.Remaining), formatRupiahPlain(budget.Spent), formatRupiahPlain(budget.OverallLimit))
	case len(unbudgeted) > 0 && len(budget.Categories) > 0:
		fmt.Fprintf(&b, "Belum ada kategori anggaran yang terlampaui pada %s, tetapi ada pengeluaran di kategori yang belum dianggarkan:", r.Label)
	case len(warnings) > 0:
		fmt.Fprintf(&b, "Belum ada kategori yang terlampaui pada %s, tetapi %d kategori mendekati batas (terpakai Rp%s dari Rp%s):",
			r.Label, len(warnings), formatRupiahPlain(budget.Spent), formatRupiahPlain(budget.OverallLimit))
	default:
		fmt.Fprintf(&b, "Semua pengeluaran pada %s masih sesuai anggaran: terpakai Rp%s dari batas Rp%s, sisa Rp%s.",
			r.Label, formatRupiahPlain(budget.Spent), formatRupiahPlain(budget.OverallLimit), formatRupiahPlain(budget.Remaining))
	}

	if len(warnings) > 0 && len(exceeded) == 0 {
		if len(unbudgeted) > 0 {
			b.WriteString("\n\nKategori mendekati batas:")
		}
		for _, cat := range warnings {
			fmt.Fprintf(&b, "\n- **%s**: terpakai Rp%s dari batas Rp%s (%.0f%%)",
				cat.Name, formatRupiahPlain(cat.Spent), formatRupiahPlain(cat.Limit), cat.Percent*100)
		}
	}

	if len(budget.Categories) > 0 && len(unbudgeted) > 0 {
		if len(exceeded) > 0 || budget.Remaining < 0 {
			b.WriteString("\n\nPengeluaran di luar alokasi kategori:")
		}
		limit := min(4, len(unbudgeted))
		for _, u := range unbudgeted[:limit] {
			fmt.Fprintf(&b, "\n- **%s**: Rp%s (belum ada alokasi anggaran)", u.Name, formatRupiahPlain(u.Total))
		}
	}
	if len(offBudgetItems) > 0 && (len(exceeded) > 0 || len(unbudgeted) > 0 || budget.Remaining < 0) {
		b.WriteString("\n\nTransaksi terkait terbesar:")
		limit := min(3, len(offBudgetItems))
		for _, item := range offBudgetItems[:limit] {
			fmt.Fprintf(&b, "\n- **%s** (%s): Rp%s", item.Description, shortISODate(item.OccurredAt), formatRupiahPlain(item.Amount))
		}
	}

	var cardUnbudgeted []CategorySpendDTO
	if len(budget.Categories) > 0 {
		cardUnbudgeted = unbudgeted
	}

	return b.String(), Card{
		Type:       "budget_status",
		Title:      "Budget " + r.Label,
		Budget:     budget,
		Categories: cardUnbudgeted,
		Items:      offBudgetItems,
	}, nil
}

func (s *Service) handleWeeklySpendingAdvice(ctx context.Context, q *generated.Queries, userID uuid.UUID) (string, Card, error) {
	dashboard, err := s.Dashboard(ctx, q, userID, "this_month")
	if err != nil {
		return "", Card{}, err
	}
	if dashboard.Budget == nil {
		reply := fmt.Sprintf(
			"Belum ada budget aktif untuk bulan ini, jadi aku belum bisa menentukan batas belanja 7 hari yang aman. Pengeluaran tercatat bulan ini Rp%s. Buat budget bulanan dulu agar sarannya punya batas yang jelas.",
			formatRupiahPlain(dashboard.Summary.Expense),
		)
		return reply, Card{Type: "recommendation", Title: "Perlu budget bulanan", Body: reply}, nil
	}
	plan := dashboard.WeeklySpendingPlan
	if plan == nil {
		reply := "Data tagihan belum bisa dimuat, jadi aku belum bisa menghitung pagu belanja dengan aman. Coba lagi sebentar."
		return reply, Card{Type: "recommendation", Title: "Pagu belum tersedia", Body: reply}, nil
	}
	window := "7 hari ke depan"
	if plan.Days < 7 {
		window = fmt.Sprintf("%d hari tersisa bulan ini", plan.Days)
	}
	reply := fmt.Sprintf(
		"Untuk %s, pagu belanja yang disarankan sekitar Rp%s total, atau Rp%s per hari. Hitungan memakai sisa budget Rp%s, menyisihkan Rp%s untuk tagihan belum lunas yang jatuh tempo bulan ini, lalu membagi sisa ke %d hari kalender. Ini batas perencanaan, bukan kewajiban untuk menghabiskan seluruhnya.",
		window,
		formatRupiahPlain(plan.SuggestedTotal),
		formatRupiahPlain(plan.SuggestedDaily),
		formatRupiahPlain(plan.BudgetRemaining),
		formatRupiahPlain(plan.ReservedPayables),
		plan.DaysRemainingInMonth,
	)
	if len(dashboard.TopCategories) > 0 {
		top := dashboard.TopCategories[0]
		reply += fmt.Sprintf(" Pengeluaran terbesar bulan ini ada di %s sebesar Rp%s; cek kebutuhan sebelum menambah belanja di kategori itu.",
			top.Name, formatRupiahPlain(top.Total))
	}
	return reply, Card{
		Type:     "recommendation",
		Title:    fmt.Sprintf("Pagu belanja %d hari", plan.Days),
		Body:     reply,
		Amount:   plan.SuggestedTotal,
		Currency: "IDR",
	}, nil
}

func isUpcomingSpendingAdvice(text string) bool {
	lower := strings.ToLower(text)
	hasWindow := strings.Contains(lower, "7 hari") ||
		strings.Contains(lower, "tujuh hari") ||
		strings.Contains(lower, "seminggu") ||
		strings.Contains(lower, "satu minggu") ||
		strings.Contains(lower, "sepekan")
	hasFuture := strings.Contains(lower, "ke depan") ||
		strings.Contains(lower, "kedepan") ||
		strings.Contains(lower, "mendatang") ||
		strings.Contains(lower, "selanjutnya")
	hasSpending := strings.Contains(lower, "pengeluaran") ||
		strings.Contains(lower, "belanja")
	return hasWindow && hasFuture && hasSpending
}

func (s *Service) handleCreate(ctx context.Context, q *generated.Queries, userID uuid.UUID, conversationID pgtype.UUID, text string, intent ai.Intent, source string, wc WriteContext) (string, Card, error) {
	// Deterministic guard: a question or hypothetical never writes money, even
	// when the model misclassifies it as create_transaction (PRD §22.3).
	if isSpeculativeQuestion(strings.ToLower(text)) {
		return "Sepertinya kamu bertanya tentang kemungkinan, bukan mencatat transaksi. Kalau mau mencatat, tuliskan perintahnya, misalnya: catat makan siang 25rb.",
			Card{
				Type:  "recommendation",
				Title: "Perlu konfirmasi",
				Body:  "Pertanyaan atau pengandaian tidak langsung dicatat sebagai transaksi.",
			}, nil
	}

	input := CreateTransactionInput{
		Type:        strings.TrimSpace(intent.Type),
		Amount:      intent.Amount,
		Description: strings.TrimSpace(intent.Description),
		Source:      "chat",
	}
	if source == "voice" {
		input.Source = "voice"
	}
	if input.Type == "" {
		input.Type = "expense"
	}
	if input.Type != "income" && input.Type != "expense" && input.Type != "transfer" {
		return unsupportedTransactionTypeClarification()
	}

	if len(intent.Items) >= 2 {
		if input.Type == "transfer" {
			return "Transfer hanya bisa dicatat sebagai satu transaksi dengan akun asal dan tujuan. Pisahkan transaksi lain ke pesan berbeda.",
				Card{Type: "clarification", Title: "Transfer harus satu transaksi", MissingFields: []string{"type"}, NeedsReply: true}, nil
		}
		for _, item := range intent.Items {
			itemType := strings.ToLower(strings.TrimSpace(item.Type))
			if itemType == "" {
				itemType = input.Type
			}
			if itemType != "income" && itemType != "expense" {
				return unsupportedTransactionTypeClarification()
			}
		}
		for _, item := range intent.Items {
			itemType := strings.ToLower(strings.TrimSpace(item.Type))
			if itemType == "" {
				itemType = input.Type
			}
			if !isBareMultiItemDescription(item.Description) {
				continue
			}
			itemInput := CreateTransactionInput{
				Type:        itemType,
				Amount:      item.Amount,
				Description: strings.TrimSpace(item.Description),
				Source:      input.Source,
			}
			missing := []string{"description"}
			if item.Amount <= 0 {
				missing = append(missing, "amount")
			}
			return s.clarify(ctx, q, userID, conversationID, itemInput, missing,
				"Sebutkan objek transaksi yang dimaksud, misalnya: bayar listrik 50rb.")
		}
	}

	categories, err := s.ListCategories(ctx, q, userID, "")
	if err != nil {
		return "", Card{}, err
	}

	if len(intent.Items) >= 2 {
		if segments := s.buildMultiInputsFromAI(ctx, q, userID, intent.Items, categories, input.Source); segments != nil {
			if date := parseRelativeDate(text, s.Now(), s.location(ctx, q, userID)); date != nil {
				for i := range segments {
					segments[i].input.OccurredAt = date
				}
			}
			return s.createMultiple(ctx, q, userID, segments, categories, wc)
		}
	}

	// Legacy JSON responses and incomplete AI item lists retain the text splitter.
	if segments := s.buildMultiInputs(ctx, q, userID, text, input.Type, input.Source); segments != nil {
		if date := parseRelativeDate(text, s.Now(), s.location(ctx, q, userID)); date != nil {
			for i := range segments {
				segments[i].input.OccurredAt = date
			}
		}
		return s.createMultiple(ctx, q, userID, segments, categories, wc)
	}
	amount, askAmount := resolveCreateAmount(input.Amount, text)
	if askAmount {
		input.Amount = 0 // the draft must wait for the user to settle the conflict
		return s.clarify(ctx, q, userID, conversationID, input, []string{"amount"},
			"Aku menemukan nominal yang berbeda antara angka di pesan dan hasil analisis. Sebutkan nominal yang benar, misalnya: 18rb.")
	}
	input.Amount = amount
	// Day references ("kemarin", "tgl 15") set occurredAt in the user's zone
	// and never leak into the description.
	loc := s.location(ctx, q, userID)
	if date := parseRelativeDate(text, s.Now(), loc); date != nil {
		input.OccurredAt = date
		// The heuristic or model may already have filled the description, and
		// may have mangled the date phrase while doing so.
		input.Description = descriptionForDatedText(text, input.Description)
	}
	if input.Description == "" {
		input.Description = cleanDescription(stripDateWords(text))
	}

	missing := make([]string, 0, 2)
	if input.Amount <= 0 {
		missing = append(missing, "amount")
	}
	// A verb with no object ("bayar 50 ribu") would store a meaningless row,
	// so the assistant asks instead of guessing (PRD §7.4).
	if input.Description == "" || isGenericDescription(input.Description) {
		missing = append(missing, "description")
	}
	if len(missing) > 0 {
		return s.clarify(ctx, q, userID, conversationID, input, missing, "Aku butuh sedikit info lagi sebelum mencatat.")
	}

	// Category: prefer the mapped name, then a deterministic name match.
	var categoryID *string
	if intent.CategoryName != "" {
		if category, matched, ambiguous := matchCategoryByNormalizedName(categories, input.Type, intent.CategoryName); matched && !ambiguous {
			id := category.ID
			categoryID = &id
		}
	}
	for _, category := range categories {
		if category.Kind != input.Type {
			continue
		}
		if categoryID != nil {
			break
		}
		if categoryID == nil && stringMatchesQuery(strings.ToLower(category.Name), strings.ToLower(text)) {
			id := category.ID
			categoryID = &id
		}
	}
	input.CategoryID = categoryID

	// Account: match a named account, otherwise let the service resolve default.
	if intent.AccountName != "" {
		accounts, err := s.ListAccounts(ctx, q, userID)
		if err == nil {
			for _, account := range accounts {
				if strings.EqualFold(account.Name, intent.AccountName) {
					id := account.ID
					input.AccountID = &id
					break
				}
			}
		}
	}

	// Transfers need two distinct accounts. Ask instead of letting the service
	// reject the row with "akun asal dan tujuan harus berbeda" (PRD §7.4).
	if input.Type == "transfer" && (input.FromAccountID == nil || input.ToAccountID == nil) {
		accounts, err := s.ListAccounts(ctx, q, userID)
		if err != nil {
			return "", Card{}, err
		}
		input.FromAccountID, input.ToAccountID = resolveTransferAccounts(accounts, text, input.FromAccountID, input.ToAccountID)
		if input.FromAccountID == nil || input.ToAccountID == nil ||
			*input.FromAccountID == *input.ToAccountID {
			if len(accounts) < 2 {
				return "Untuk transfer kamu butuh dua akun yang berbeda. Tambah akun dulu di halaman Profil, lalu coba lagi.",
					Card{
						Type:  "recommendation",
						Title: "Butuh dua akun",
						Body:  "Transfer memerlukan akun asal dan akun tujuan yang berbeda. Kelola akun di halaman Profil.",
					}, nil
			}
			return s.clarify(ctx, q, userID, conversationID, input,
				[]string{"fromAccountId", "toAccountId"},
				"Sebutkan akun asal dan tujuan, misalnya: pindah 300rb dari BCA ke Cash.")
		}
	}

	// Confidence gate: an unsure model asks instead of writing. The parsed
	// input parks in a draft until the user replies to confirm.
	if needsCreateConfirmation(intent.Confidence) {
		return s.clarify(ctx, q, userID, conversationID, input, nil,
			fmt.Sprintf("Aku belum yakin dengan maksudmu. Catat %s sebesar Rp%s? Balas \"ya\" untuk menyimpan.", input.Description, formatRupiahPlain(input.Amount)))
	}

	learnedWarning := s.applyLearnedCategorySuggestion(ctx, q, userID, &input)
	tx, warnings, err := s.CreateTransaction(ctx, q, userID, input, wc)
	if err != nil {
		var domain *Error
		if errors.As(err, &domain) && domain.Code == CodeValidation {
			fields := []string{"accountId"}
			if strings.Contains(domain.Message, "Akun belum dipilih") {
				return s.clarify(ctx, q, userID, conversationID, input, fields, "Pilih akun dulu ya, karena kamu punya lebih dari satu akun.")
			}
		}
		return "", Card{}, err
	}
	if learnedWarning != nil {
		warnings = append([]Warning{*learnedWarning}, warnings...)
	}

	title := "Tercatat: " + tx.Description
	reply := "Siap, " + tx.Description + " sebesar Rp" + formatRupiahPlain(tx.Amount) + " sudah dicatat."
	if len(warnings) > 0 {
		reply += " " + warnings[0].Message + "."
	}
	return reply, Card{
		Type:        "transaction_result",
		Title:       title,
		Body:        reply,
		Transaction: &tx,
		Warnings:    warnings,
	}, nil
}

func unsupportedTransactionTypeClarification() (string, Card, error) {
	reply := "Tipe transaksi yang didukung adalah pemasukan, pengeluaran, atau transfer. Payable dan receivable hanya untuk invoice. Sebutkan tipe transaksi yang dimaksud."
	return reply, Card{
		Type:          "clarification",
		Title:         "Tipe transaksi belum didukung",
		Body:          reply,
		MissingFields: []string{"type"},
		NeedsReply:    true,
	}, nil
}

func (s *Service) handleBudgetProposal(ctx context.Context, q *generated.Queries, userID uuid.UUID, text string, intent ai.Intent, periodRaw string, wc WriteContext) (string, Card, error) {
	r, err := s.resolvePeriod(ctx, q, userID, periodRaw)
	if err != nil {
		return "", Card{}, err
	}
	budget, err := s.budgetForPeriod(ctx, q, userID, r)
	if err != nil {
		return "", Card{}, err
	}
	if budget == nil {
		return "Kamu belum punya budget aktif untuk " + r.Label + ".",
			Card{Type: "recommendation", Title: "Belum ada budget", Body: "Buat budget pertama di halaman Budget, lalu aku bisa mengusulkan perubahan."}, nil
	}

	amount := intent.Amount
	if amount <= 0 {
		if match := anyAmountRe.FindStringSubmatch(text); match != nil {
			if parsed, ok := parseRupiahNumber(match[1], match[2]); ok {
				amount = parsed
			}
		}
	}
	if amount <= 0 {
		return "Sebutkan nominal budget yang kamu inginkan, misalnya: ubah budget jadi 4jt.",
			Card{Type: "clarification", Title: "Nominal budget belum jelas", MissingFields: []string{"overallLimit"}, NeedsReply: true}, nil
	}

	changes := BudgetChanges{OverallLimit: &amount}
	categories, err := s.ListCategories(ctx, q, userID, "expense")
	if err != nil {
		return "", Card{}, err
	}
	category, requestedName, categoryMentioned, categoryFound := selectBudgetProposalCategory(categories, intent.CategoryName, text)
	if categoryMentioned {
		if !categoryFound {
			reply := fmt.Sprintf("Aku tidak menemukan kategori pengeluaran %q di daftar kategorimu. Sebutkan nama kategori yang tersedia.", requestedName)
			return reply, Card{
				Type:          "clarification",
				Title:         "Kategori budget belum jelas",
				Body:          reply,
				MissingFields: []string{"category"},
				NeedsReply:    true,
			}, nil
		}

		allocations := make([]AllocationInput, 0, len(budget.Categories)+1)
		var allocated int64
		updated := false
		for _, existing := range budget.Categories {
			limit := existing.Limit
			if existing.CategoryID == category.ID {
				limit = amount
				updated = true
			}
			allocations = append(allocations, AllocationInput{CategoryID: existing.CategoryID, LimitAmount: limit})
			allocated += limit
		}
		if !updated {
			allocations = append(allocations, AllocationInput{CategoryID: category.ID, LimitAmount: amount})
			allocated += amount
		}
		if allocated > budget.OverallLimit {
			reply := fmt.Sprintf("Total alokasi kategori akan menjadi Rp%s, melebihi batas total budget Rp%s. Sebutkan nominal kategori yang sesuai dengan batas total tersebut.",
				formatRupiahPlain(allocated), formatRupiahPlain(budget.OverallLimit))
			return reply, Card{
				Type:          "clarification",
				Title:         "Alokasi melebihi batas total",
				Body:          reply,
				MissingFields: []string{"amount"},
				NeedsReply:    true,
			}, nil
		}
		changes = BudgetChanges{Allocations: &allocations}
	}

	proposal, err := s.CreateProposal(ctx, q, userID, CreateProposalInput{
		BudgetID:  budget.ID,
		Changes:   changes,
		Rationale: strPtr("Diusulkan lewat asisten"),
	}, wc)
	if err != nil {
		return "", Card{}, err
	}
	return "Aku sudah menyiapkan proposal budget. Perubahan baru berlaku setelah kamu setujui.",
		Card{Type: "budget_proposal", Title: "Usulan budget baru", Body: "Setujui untuk menerapkan.", Proposal: &proposal}, nil
}

func selectBudgetProposalCategory(categories []CategoryDTO, categoryName, text string) (CategoryDTO, string, bool, bool) {
	categoryName = strings.TrimSpace(categoryName)
	textName := budgetCategoryNameFromText(text)

	if categoryName != "" {
		if category, ok := matchBudgetProposalCategory(categories, categoryName); ok {
			return category, categoryName, true, true
		}
	}
	if textName != "" {
		if category, ok := matchBudgetProposalCategory(categories, textName); ok {
			return category, textName, true, true
		}
		return CategoryDTO{}, textName, true, false
	}
	if categoryName != "" {
		return CategoryDTO{}, categoryName, true, false
	}
	return CategoryDTO{}, "", false, false
}

func budgetCategoryNameFromText(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, word := range words {
		if word != "budget" && word != "anggaran" {
			continue
		}
		for j := i + 1; j < len(words); j++ {
			candidate := words[j]
			switch candidate {
			case "untuk", "kategori", "bulanan":
				continue
			case "jadi", "menjadi", "sebesar", "total", "keseluruhan", "baru", "naik", "turun":
				return ""
			}
			if len(candidate) == 0 || unicode.IsDigit([]rune(candidate)[0]) {
				return ""
			}
			return candidate
		}
		return ""
	}
	return ""
}

func matchBudgetProposalCategory(categories []CategoryDTO, name string) (CategoryDTO, bool) {
	if category, matched, ambiguous := matchCategoryByNormalizedName(categories, "expense", name); matched {
		return category, true
	} else if ambiguous {
		return CategoryDTO{}, false
	}
	name = normalizeCategoryName(name)
	if len([]rune(name)) < 4 {
		return CategoryDTO{}, false
	}
	var matched CategoryDTO
	for _, category := range categories {
		if category.Kind != "expense" {
			continue
		}
		for _, word := range strings.Fields(normalizeCategoryName(category.Name)) {
			if strings.HasPrefix(word, name) || strings.HasPrefix(name, word) {
				if matched.ID != "" && matched.ID != category.ID {
					return CategoryDTO{}, false
				}
				matched = category
			}
		}
	}
	return matched, matched.ID != ""
}

func hasUngroundedRupiah(answer, groundingContext string) bool {
	allowed := make(map[string]struct{})
	for _, match := range rupiahAnswerRe.FindAllStringSubmatch(groundingContext, -1) {
		if match[2] != "" {
			continue
		}
		allowed[strings.ReplaceAll(match[1], ".", "")] = struct{}{}
	}
	for _, match := range rupiahAnswerRe.FindAllStringSubmatch(answer, -1) {
		if match[2] != "" {
			continue
		}
		if _, ok := allowed[strings.ReplaceAll(match[1], ".", "")]; !ok {
			return true
		}
	}
	return false
}

// handleBalance menampilkan saldo per akun dan totalnya. Angka datang dari
// ListAccountBalances (ledger backend); balasan disusun server sebagai
// paragraf lalu poin "- " agar RichReply menyajikannya sebagai daftar rapi.
func (s *Service) handleBalance(ctx context.Context, q *generated.Queries, userID uuid.UUID) (string, Card, error) {
	accounts, err := s.ListAccounts(ctx, q, userID)
	if err != nil {
		return "", Card{}, err
	}
	if len(accounts) == 0 {
		return "Belum ada akun. Tambahkan akun dulu di halaman Profil agar saya bisa menampilkan saldo.",
			Card{Type: "recommendation", Title: "Belum ada akun", Body: "Kelola akun di halaman Profil."}, nil
	}
	var total int64
	for _, account := range accounts {
		total += account.Balance
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Total saldo kamu Rp%s dari %d akun.\n\n", formatRupiahPlain(total), len(accounts))
	for i, account := range accounts {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "- %s: Rp%s", account.Name, formatRupiahPlain(account.Balance))
	}
	return b.String(), Card{
		Type:     "account_balance",
		Title:    "Saldo akun",
		Body:     "Saldo = saldo awal plus mutasi transaksi aktif.",
		Accounts: accounts,
	}, nil
}

// handleDelete mencari kandidat transaksi yang dimaksud pengguna dan
// MENUNGGU konfirmasi lewat tombol di kartu; tidak ada baris yang dihapus
// di sini (Ai_intent.md: perubahan data butuh persetujuan pengguna).
func (s *Service) handleDelete(ctx context.Context, q *generated.Queries, userID uuid.UUID, text string, intent ai.Intent, periodRaw string) (string, Card, error) {
	queryText := strings.TrimSpace(intent.Query)
	if queryText == "" {
		queryText = text
	}
	amount := intent.Amount
	if amount <= 0 {
		if parsed, ok := parseExplicitMoneyAmount(queryText); ok {
			amount = parsed
		} else if parsed, ok := parseExplicitMoneyAmount(text); ok {
			amount = parsed
		}
	}
	candidates, filters, err := s.deleteCandidates(ctx, q, userID, queryText, periodRaw, amount, 5)
	if err != nil {
		return "", Card{}, err
	}
	switch {
	case len(candidates) == 0:
		return "Aku tidak menemukan transaksi aktif yang cocok. Sebutkan deskripsi atau nominalnya, misalnya: hapus transaksi makan siang 25rb.",
			Card{
				Type:  "recommendation",
				Title: "Tidak ada yang cocok",
				Body:  "Penghapusan selalu menampilkan kandidat dulu, tidak pernah langsung menghapus.",
			}, nil
	case len(candidates) == 1:
		tx := candidates[0]
		return fmt.Sprintf("Transaksi ditemukan: **%s** sebesar Rp%s (%s). Periksa detail di bawah, lalu tekan Hapus transaksi untuk membatalkannya.",
				tx.Description, formatRupiahPlain(tx.Amount), shortISODate(tx.OccurredAt)),
			Card{
				Type:        "delete_confirmation",
				Title:       "Hapus transaksi?",
				Body:        filters.Interpreted,
				Transaction: &tx,
			}, nil
	default:
		return formatDeleteCandidatesReply(candidates),
			Card{
				Type:  "historical_search",
				Title: "Kandidat transaksi",
				Body:  filters.Interpreted,
				Items: candidates,
			}, nil
	}
}

// deleteCandidates finds the active transactions a delete_transaction intent
// points at. Structured filters (period, type, amounts) narrow first, then
// whole phrase match, then token-overlap scoring. When filters fail to match any
// row it returns empty instead of dumping unrelated transactions.
func (s *Service) deleteCandidates(ctx context.Context, q *generated.Queries, userID uuid.UUID, raw, periodRaw string, amount int64, limit int) ([]TransactionDTO, SearchFilters, error) {
	filters, err := s.ParseSearch(ctx, q, userID, raw)
	if err != nil {
		return nil, SearchFilters{}, err
	}
	if filters.Period == "" && strings.TrimSpace(periodRaw) != "" {
		filters.Period = periodRaw
	}
	if amount > 0 {
		filters.MinAmount = &amount
		filters.MaxAmount = &amount
	}

	base := ListTransactionsInput{
		Type:       filters.Type,
		CategoryID: filters.CategoryID,
		Period:     filters.Period,
		Limit:      limit,
		MinAmount:  filters.MinAmount,
		MaxAmount:  filters.MaxAmount,
	}

	if filters.Text != "" {
		whole := base
		whole.Q = filters.Text
		page, err := s.ListTransactions(ctx, q, userID, whole)
		if err != nil {
			return nil, SearchFilters{}, err
		}
		if len(page.Items) > 0 {
			return page.Items, filters, nil
		}

		// Multi-word queries like "pembelian jam tangan fossil" may contain an
		// extra descriptor not stored in the DB description; score recent rows
		// matching structured filters by token overlap instead.
		pool := base
		pool.Limit = 50
		candidates, err := s.ListTransactions(ctx, q, userID, pool)
		if err != nil {
			return nil, SearchFilters{}, err
		}
		matched := scoreDeleteCandidates(candidates.Items, filters.Text, limit)
		if len(matched) > 0 {
			return matched, filters, nil
		}
		return nil, filters, nil
	}

	hasConstraint := filters.Type != "" || filters.CategoryID != "" || filters.Period != "" ||
		filters.MinAmount != nil || filters.MaxAmount != nil
	if !hasConstraint {
		// Unconstrained "hapus transaksi": return at most recent limit for user choice.
		page, err := s.ListTransactions(ctx, q, userID, base)
		if err != nil {
			return nil, SearchFilters{}, err
		}
		return page.Items, filters, nil
	}

	page, err := s.ListTransactions(ctx, q, userID, base)
	if err != nil {
		return nil, SearchFilters{}, err
	}
	return page.Items, filters, nil
}

// scoreDeleteCandidates ranks active rows by how many keywords from query
// appear in description/category/merchant, returning only highest-scoring rows.
func scoreDeleteCandidates(items []TransactionDTO, query string, limit int) []TransactionDTO {
	tokens := meaningfulTokens(query)
	if len(tokens) == 0 {
		return nil
	}
	type scored struct {
		item  TransactionDTO
		score int
	}
	var hits []scored
	bestScore := 0
	for _, item := range items {
		hay := strings.ToLower(item.Description)
		if item.CategoryName != nil {
			hay += " " + strings.ToLower(*item.CategoryName)
		}
		if item.MerchantName != nil {
			hay += " " + strings.ToLower(*item.MerchantName)
		}
		score := 0
		for _, tok := range tokens {
			if strings.Contains(hay, tok) {
				score++
			}
		}
		if score > 0 {
			if score > bestScore {
				bestScore = score
			}
			hits = append(hits, scored{item: item, score: score})
		}
	}
	if bestScore == 0 {
		return nil
	}
	out := make([]TransactionDTO, 0, min(limit, len(hits)))
	for _, h := range hits {
		if h.score == bestScore {
			out = append(out, h.item)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func (s *Service) clarify(ctx context.Context, q *generated.Queries, userID uuid.UUID, conversationID pgtype.UUID, input CreateTransactionInput, missing []string, body string) (string, Card, error) {
	payload, err := json.Marshal(input)
	if err != nil {
		return "", Card{}, err
	}
	draft, err := q.CreateDraft(ctx, generated.CreateDraftParams{
		UserID:         pgUUIDValue(userID),
		ConversationID: conversationID,
		Payload:        payload,
		MissingFields:  missing,
	})
	if err != nil {
		return "", Card{}, mapDBError(err)
	}
	return body, Card{
		Type:          "clarification",
		Title:         "Butuh konfirmasi",
		Body:          body,
		MissingFields: missing,
		DraftID:       uuidString(draft.ID),
		DraftData:     payload,
		NeedsReply:    true,
	}, nil
}

// tryResolveDraft continues an outstanding clarification. A message that
// clearly starts a new question/command is left to the normal intent router.
func (s *Service) tryResolveDraft(
	ctx context.Context,
	q *generated.Queries,
	userID uuid.UUID,
	conversationID pgtype.UUID,
	text string,
	source string,
	wc WriteContext,
) (string, Card, bool, error) {
	if draftStartsNewTopic(text) {
		return "", Card{}, false, nil
	}

	lower := strings.ToLower(text)
	draft, err := q.GetPendingDraft(ctx, pgUUIDValue(userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", Card{}, false, nil
	}
	if err != nil {
		return "", Card{}, false, mapDBError(err)
	}
	// A draft belongs to one thread; ignore it when the user switched topics.
	if draft.ConversationID.Valid && conversationID.Valid && draft.ConversationID != conversationID {
		return "", Card{}, false, nil
	}

	var payload CreateTransactionInput
	if err := json.Unmarshal(draft.Payload, &payload); err != nil {
		return "", Card{}, false, err
	}

	if payload.Amount <= 0 {
		if amount, ok := parseAmountFromText(text); ok {
			payload.Amount = amount
		}
	}
	// An empty or generic description ("bayar") is replaced by the reply.
	if payload.Description == "" || isGenericDescription(payload.Description) {
		// cleanDescription already drops the amount; strip date words first so
		// a reply like "tgl 15 oktober" is not half-eaten (ISSUE-14).
		if desc := cleanDescription(stripDateWords(text)); desc != "" && !isGenericDescription(desc) {
			payload.Description = desc
		}
	}
	if payload.AccountID == nil && containsField(draft.MissingFields, "accountId") {
		accounts, err := s.ListAccounts(ctx, q, userID)
		if err == nil {
			for _, account := range accounts {
				if strings.Contains(lower, strings.ToLower(account.Name)) {
					id := account.ID
					payload.AccountID = &id
					break
				}
			}
		}
	}
	if payload.Source == "" {
		payload.Source = "chat"
		if source == "voice" {
			payload.Source = "voice"
		}
	}

	// The reply may name the two transfer accounts ("dari BCA ke Cash").
	if payload.Type == "transfer" && (payload.FromAccountID == nil || payload.ToAccountID == nil) {
		accounts, err := s.ListAccounts(ctx, q, userID)
		if err == nil {
			payload.FromAccountID, payload.ToAccountID = resolveTransferAccounts(accounts, text, payload.FromAccountID, payload.ToAccountID)
		}
	}

	missing := make([]string, 0, 3)
	for _, field := range draft.MissingFields {
		switch field {
		case "amount":
			if payload.Amount <= 0 {
				missing = append(missing, field)
			}
		case "description":
			if payload.Description == "" || isGenericDescription(payload.Description) {
				missing = append(missing, field)
			}
		case "accountId":
			if payload.AccountID == nil {
				missing = append(missing, field)
			}
		case "fromAccountId":
			if payload.FromAccountID == nil {
				missing = append(missing, field)
			}
		case "toAccountId":
			if payload.ToAccountID == nil {
				missing = append(missing, field)
			}
		default:
			missing = append(missing, field)
		}
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", Card{}, true, err
	}

	if len(missing) > 0 {
		updated, err := q.UpdateDraft(ctx, generated.UpdateDraftParams{
			Payload:       encoded,
			MissingFields: missing,
			ID:            draft.ID,
			UserID:        pgUUIDValue(userID),
		})
		if err != nil {
			return "", Card{}, true, mapDBError(err)
		}
		body := "Aku butuh sedikit info lagi sebelum mencatat."
		return body, Card{
			Type:          "clarification",
			Title:         "Butuh konfirmasi",
			Body:          body,
			MissingFields: missing,
			DraftID:       uuidString(updated.ID),
			DraftData:     encoded,
			NeedsReply:    true,
		}, true, nil
	}

	learnedWarning := s.applyLearnedCategorySuggestion(ctx, q, userID, &payload)
	tx, warnings, err := s.CreateTransaction(ctx, q, userID, payload, wc)
	if err != nil {
		return "", Card{}, true, err
	}
	if learnedWarning != nil {
		warnings = append([]Warning{*learnedWarning}, warnings...)
	}
	if err := q.ResolveDraft(ctx, generated.ResolveDraftParams{
		ID:     draft.ID,
		UserID: pgUUIDValue(userID),
	}); err != nil {
		return "", Card{}, true, mapDBError(err)
	}

	reply := "Siap, " + tx.Description + " sebesar Rp" + formatRupiahPlain(tx.Amount) + " sudah dicatat."
	if len(warnings) > 0 {
		reply += " " + warnings[0].Message + "."
	}
	return reply, Card{
		Type:        "transaction_result",
		Title:       "Tercatat: " + tx.Description,
		Body:        reply,
		Transaction: &tx,
		Warnings:    warnings,
		DraftID:     uuidString(draft.ID),
	}, true, nil
}

func draftStartsNewTopic(text string) bool {
	if isUpcomingSpendingAdvice(text) {
		return true
	}
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"berapa", "cari", "riwayat", "budget", "anggaran", "ringkasan", "total", "pengeluaran",
		"paling besar", "termahal", "terbesar", "tampilkan", "lihat daftar", "daftar transaksi",
		"lihat transaksi", "cek transaksi",
		"mengapa", "kenapa", "naik", "meningkat", "invoice", "faktur", "tagihan",
		"estimasi", "proyeksi", "prediksi", "cash flow", "arus kas", "mutasi",
		"bulan depan",
		// Pertanyaan/baru (cek saldo, hapus transaksi, cek transaksi) tidak
		// boleh tertelan draft pencatatan yang masih menunggu.
		"cek", "hapus", "batalkan", "saldo",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func containsField(fields []string, wanted string) bool {
	for _, field := range fields {
		if field == wanted {
			return true
		}
	}
	return false
}

// resolveTransferAccounts fills the missing sides of a transfer from the
// sentence: "pindah 300rb dari BCA ke Cash" → from=BCA, to=Cash. It prefers
// the preposition that introduces each side, then falls back to naming any two
// distinct accounts in the reply. Equal accounts are discarded so the caller
// asks again instead of storing a broken row.
func resolveTransferAccounts(accounts []AccountDTO, text string, from, to *string) (*string, *string) {
	if from != nil && to != nil {
		return from, to
	}
	lower := strings.ToLower(text)

	if from == nil {
		from = accountMentionedAfter(accounts, lower, "dari ")
	}
	if to == nil {
		to = accountMentionedAfter(accounts, lower, "ke ")
	}

	if from == nil || to == nil {
		mentioned := make([]string, 0, len(accounts))
		for i := range accounts {
			name := strings.ToLower(accounts[i].Name)
			if name != "" && strings.Contains(lower, name) {
				mentioned = append(mentioned, accounts[i].ID)
			}
		}
		if from == nil && len(mentioned) > 0 {
			id := mentioned[0]
			from = &id
		}
		if to == nil {
			for _, id := range mentioned {
				if from == nil || id != *from {
					chosen := id
					to = &chosen
					break
				}
			}
		}
	}

	if from != nil && to != nil && *from == *to {
		return nil, nil
	}
	return from, to
}

// accountMentionedAfter returns the account named right after a preposition,
// cutting the phrase at the next preposition or conjunction.
func accountMentionedAfter(accounts []AccountDTO, lower, prefix string) *string {
	idx := strings.Index(lower, prefix)
	if idx < 0 {
		return nil
	}
	rest := lower[idx+len(prefix):]
	for _, stop := range []string{" ke ", " untuk ", " dan ", ",", "."} {
		if cut := strings.Index(rest, stop); cut >= 0 {
			rest = rest[:cut]
		}
	}
	rest = strings.TrimSpace(rest)
	for i := range accounts {
		name := strings.ToLower(accounts[i].Name)
		if name != "" && strings.Contains(rest, name) {
			id := accounts[i].ID
			return &id
		}
	}
	return nil
}

// ListConversations returns recent threads.
func (s *Service) ListConversations(ctx context.Context, q *generated.Queries, userID uuid.UUID, limit int) ([]ConversationDTO, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := q.ListConversations(ctx, generated.ListConversationsParams{
		UserID: pgUUIDValue(userID),
		Limit:  int32(limit),
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]ConversationDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, ConversationDTO{
			ID:            uuidString(row.ID),
			Title:         row.Title,
			CreatedAt:     timestamp(row.CreatedAt).Format(time.RFC3339),
			LastMessageAt: timestamp(row.LastMessageAt).Format(time.RFC3339),
		})
	}
	return out, nil
}

// GetConversation returns the message history of one thread.
func (s *Service) GetConversation(ctx context.Context, q *generated.Queries, userID uuid.UUID, id string) ([]MessageDTO, error) {
	conversationID, err := parseUUID(id)
	if err != nil {
		return nil, err
	}
	if _, err := q.GetConversationForUser(ctx, generated.GetConversationForUserParams{
		ID:     pgUUIDValue(conversationID),
		UserID: pgUUIDValue(userID),
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, NotFound("Percakapan")
		}
		return nil, mapDBError(err)
	}
	rows, err := q.ListAssistantMessages(ctx, generated.ListAssistantMessagesParams{
		ConversationID: pgUUIDValue(conversationID),
		UserID:         pgUUIDValue(userID),
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]MessageDTO, 0, len(rows))
	for _, row := range rows {
		if row.Role == "tool" {
			continue
		}
		message := MessageDTO{
			ID:        uuidString(row.ID),
			Role:      row.Role,
			Content:   row.Content,
			CreatedAt: timestamp(row.CreatedAt).Format(time.RFC3339),
		}
		if len(row.Card) > 0 {
			message.Card = json.RawMessage(row.Card)
		}
		out = append(out, message)
	}
	return out, nil
}

// DeleteConversation removes a thread and its messages.
func (s *Service) DeleteConversation(ctx context.Context, q *generated.Queries, userID uuid.UUID, id string) error {
	conversationID, err := parseUUID(id)
	if err != nil {
		return err
	}
	return mapDBError(q.DeleteConversation(ctx, generated.DeleteConversationParams{
		ID:     pgUUIDValue(conversationID),
		UserID: pgUUIDValue(userID),
	}))
}

// ---------------------------------------------------------------------------
// deterministic Indonesian intent extraction (fallback + guards)
// ---------------------------------------------------------------------------

// createConfidenceThreshold is the bar under which a create_transaction intent
// asks for confirmation instead of writing a row. Money writes are sensitive,
// so the model must be more likely right than wrong before it is trusted.
const createConfidenceThreshold = 0.6

// needsCreateConfirmation reports whether a create_transaction intent should
// wait for the user instead of writing immediately.
func needsCreateConfirmation(confidence float64) bool {
	return confidence < createConfidenceThreshold
}

// speculativeMarkers flag a sentence as a question or hypothetical, which must
// never be recorded as a transaction (PRD §22.3).
var speculativeMarkers = []string{"kalau", "kalo", "apakah", "gimana", "bagaimana", "?"}

// isSpeculativeQuestion reports whether the text reads as a question or
// hypothetical, so it can be kept out of the create_transaction path even when
// the model misclassifies it. "boros" marks a value judgement question.
func isSpeculativeQuestion(lower string) bool {
	if containsAny(lower, speculativeMarkers...) {
		return true
	}
	return strings.Contains(lower, "boros")
}

// resolveCreateAmount settles the amount for a create_transaction. The model's
// amount is authoritative once it names one; the raw text only fills the gap
// when the model returned 0. A sentence with exactly one explicit figure that
// contradicts the model asks the user instead of guessing (PRD §7.4).
func resolveCreateAmount(aiAmount int64, text string) (int64, bool) {
	if aiAmount > 0 {
		if single, ok := singleAmountFromText(text); ok && single != aiAmount {
			return aiAmount, true
		}
		return aiAmount, false
	}
	if amount, ok := parseAmountFromText(text); ok {
		return amount, false
	}
	return 0, false
}

func heuristicIntent(text string, now time.Time) ai.Intent {
	lower := strings.ToLower(text)
	// 0.8 sits above createConfidenceThreshold: the heuristic fires only on
	// explicit verbs, so a clear command still records without a confirmation.
	intent := ai.Intent{Kind: "unknown", Confidence: 0.8}
	words := wordSet(lower)

	// Aksi atas data diprioritaskan agar tidak tertelan kata kerja lain:
	// "hapus transaksi beli pulsa" jangan jatuh ke create_transaction hanya
	// karena kata "beli"; "berapa saldo" jangan jadi spending_summary.
	switch {
	case strings.Contains(lower, "mutasi") || strings.Contains(lower, "rekonsiliasi"):
		intent.Kind = "unknown"
	case strings.Contains(lower, "hapus"), strings.Contains(lower, "buang"),
		strings.Contains(lower, "hilangkan"), strings.Contains(lower, "batalkan"):
		intent.Kind = "delete_transaction"
		intent.Query = text
	case strings.Contains(lower, "invoice"), strings.Contains(lower, "faktur"),
		strings.Contains(lower, "piutang"), strings.Contains(lower, "jatuh tempo"),
		strings.Contains(lower, "belum dibayar"), strings.Contains(lower, "belum lunas"),
		(strings.Contains(lower, "tagihan") && !hasAnyWord(words, "bayar", "catat", "beli")):
		intent.Kind = "unpaid_invoices"
	case strings.Contains(lower, "estimasi"), strings.Contains(lower, "proyeksi"),
		strings.Contains(lower, "prediksi"), strings.Contains(lower, "perkiraan"),
		strings.Contains(lower, "forecast"),
		(strings.Contains(lower, "bulan depan") &&
			(strings.Contains(lower, "cash flow") || strings.Contains(lower, "arus kas") ||
				strings.Contains(lower, "keuangan") || strings.Contains(lower, "pengeluaran") ||
				strings.Contains(lower, "pemasukan"))):
		intent.Kind = "cash_flow_forecast"
	case strings.Contains(lower, "saldo"):
		intent.Kind = "balance"
	default:
		createWords := []string{"catat", "beli", "bayar", "jajan", "makan", "minum", "terima", "gaji", "tambah", "abis", "keluar", "transfer", "nabung", "pindah"}
		for _, word := range createWords {
			if _, ok := words[word]; ok {
				intent.Kind = "create_transaction"
				break
			}
		}
		// A question or hypothetical ("kalau beli hp 5jt bulan depan gimana?")
		// is advice, never a recorded transaction (PRD §22.3).
		if intent.Kind == "create_transaction" && isSpeculativeQuestion(lower) {
			intent.Kind = "unknown"
		}

		switch {
		case strings.Contains(lower, "paling besar"), strings.Contains(lower, "termahal"), strings.Contains(lower, "terbesar"):
			intent.Kind = "largest_transactions"
		case strings.Contains(lower, "tidak biasa"), strings.Contains(lower, "menyimpang"),
			strings.Contains(lower, "aneh"), strings.Contains(lower, "unusual"), strings.Contains(lower, "anomali"):
			intent.Kind = "unusual_spending"
		case ((strings.Contains(lower, "mengapa") || strings.Contains(lower, "kenapa") ||
			strings.Contains(lower, "penyebab") || strings.Contains(lower, "banding")) &&
			(strings.Contains(lower, "naik") || strings.Contains(lower, "meningkat") ||
				strings.Contains(lower, "turun") || strings.Contains(lower, "melonjak") ||
				strings.Contains(lower, "pengeluaran") || strings.Contains(lower, "bulan lalu"))) ||
			(strings.Contains(lower, "pengeluaran") &&
				(strings.Contains(lower, "naik") || strings.Contains(lower, "meningkat") ||
					strings.Contains(lower, "melonjak") || strings.Contains(lower, "turun"))):
			intent.Kind = "spending_comparison"
		case strings.Contains(lower, "cari"), strings.Contains(lower, "riwayat"),
			strings.Contains(lower, "cek transaksi"), strings.Contains(lower, "lihat transaksi"),
			strings.Contains(lower, "daftar transaksi"):
			intent.Kind = "search"
		case strings.Contains(lower, "budget"), strings.Contains(lower, "anggaran"):
			if strings.Contains(lower, "ubah") || strings.Contains(lower, "ganti") ||
				strings.Contains(lower, "naik") || strings.Contains(lower, "turun") ||
				strings.Contains(lower, "buat") || strings.Contains(lower, "tambah") {
				intent.Kind = "proposal"
			} else {
				intent.Kind = "budget_status"
			}
		case strings.Contains(lower, "berapa"), strings.Contains(lower, "ringkasan"),
			strings.Contains(lower, "total"), strings.Contains(lower, "summary"),
			strings.Contains(lower, "pengeluaran"):
			intent.Kind = "spending_summary"
		}
		if intent.Kind == "create_transaction" && strings.Contains(lower, "berapa") {
			intent.Kind = "spending_summary"
		}
	}

	switch {
	case strings.Contains(lower, "terima"), strings.Contains(lower, "gaji"),
		strings.Contains(lower, "pendapatan"), strings.Contains(lower, "income"):
		intent.Type = "income"
	case strings.Contains(lower, "transfer"), strings.Contains(lower, "pindah"):
		intent.Type = "transfer"
	default:
		intent.Type = "expense"
	}

	if amount, ok := parseAmountFromText(text); ok {
		intent.Amount = amount
	}
	intent.Description = cleanDescription(text)
	intent.Period, _ = detectPeriodPhrase(lower, now.Year())
	return intent
}

func wordSet(lower string) map[string]struct{} {
	tokens := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	set := make(map[string]struct{}, len(tokens))
	for _, tok := range tokens {
		set[tok] = struct{}{}
	}
	return set
}

func containsAny(text string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(text, n) {
			return true
		}
	}
	return false
}

func hasAnyWord(words map[string]struct{}, targets ...string) bool {
	for _, t := range targets {
		if _, ok := words[t]; ok {
			return true
		}
	}
	return false
}

func cleanDescription(text string) string {
	lower := strings.ToLower(text)
	// "tadi" is deliberately absent: stripDateWords removes the whole phrase
	// ("tadi pagi"), while dropping only "tadi" would leave "pagi" behind.
	for _, word := range []string{"tolong ", "coba ", "catat ", "tambahkan ", "tambah ", "aku ", "saya ", "barusan "} {
		lower = strings.ReplaceAll(lower, word, "")
	}
	lower = anyAmountRe.ReplaceAllString(lower, "")
	lower = strings.TrimSpace(lower)
	lower = strings.Join(strings.Fields(lower), " ")
	if len([]rune(lower)) > 120 {
		lower = string([]rune(lower)[:120])
	}
	if lower == "" {
		return ""
	}
	runes := []rune(lower)
	runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
	return string(runes)
}

// genericDescriptions are verbs with no object. Recording one would store a
// row such as "Bayar", which says nothing about what was paid, so the
// assistant asks instead of guessing (PRD §7.4 ambiguity → clarification).
var genericDescriptions = map[string]struct{}{
	"bayar": {}, "beli": {}, "belanja": {}, "belanjaan": {}, "jajan": {},
	"catat": {}, "jual": {}, "terima": {}, "kirim": {}, "keluar": {}, "masuk": {}, "transfer": {},
	"pengeluaran": {}, "pemasukan": {}, "nabung": {}, "tambah": {},
}

// isGenericDescription reports whether a description is only a verb.
func isGenericDescription(description string) bool {
	normalized := strings.Trim(strings.ToLower(strings.TrimSpace(description)), ".!?")
	_, ok := genericDescriptions[normalized]
	return ok
}

func firstLine(text string, max int) string {
	line := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	if len([]rune(line)) > max {
		line = string([]rune(line)[:max])
	}
	return line
}

func strPtr(s string) *string { return &s }

func formatSpendingSummaryReply(dashboard DashboardDTO) string {
	tail := "Selisih Rp" + formatRupiahPlain(dashboard.Summary.Net)
	if dashboard.Summary.Net < 0 {
		tail = "Defisit Rp" + formatRupiahPlain(-dashboard.Summary.Net)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Periode %s: pemasukan Rp%s, pengeluaran Rp%s, %s.",
		dashboard.Period.Label,
		formatRupiahPlain(dashboard.Summary.Income),
		formatRupiahPlain(dashboard.Summary.Expense),
		tail,
	)
	if dashboard.Summary.Income > 0 {
		fmt.Fprintf(&b, " Rasio pengeluaran %.0f%% dari pemasukan.",
			float64(dashboard.Summary.Expense)/float64(dashboard.Summary.Income)*100)
	}
	if len(dashboard.TopCategories) > 0 {
		b.WriteString("\n\nPengeluaran per kategori teratas:")
		limit := min(4, len(dashboard.TopCategories))
		for _, c := range dashboard.TopCategories[:limit] {
			fmt.Fprintf(&b, "\n- **%s**: Rp%s (%.0f%%)", c.Name, formatRupiahPlain(c.Total), c.Percent*100)
		}
	}
	return b.String()
}

func formatLargestTransactionsReply(largest LargestTransactionsDTO) string {
	if len(largest.Items) == 0 {
		return "Belum ada transaksi pada " + largest.Period.Label + "."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Transaksi terbesar pada %s:", largest.Period.Label)
	for _, item := range largest.Items {
		cat := "Tanpa kategori"
		if item.CategoryName != nil && *item.CategoryName != "" {
			cat = *item.CategoryName
		}
		fmt.Fprintf(&b, "\n- **%s** (%s, %s): Rp%s",
			item.Description, cat, shortISODate(item.OccurredAt), formatRupiahPlain(item.Amount))
	}
	return b.String()
}

func formatUnusualSpendingReply(unusual UnusualSpendingDTO) string {
	if !unusual.SufficientData {
		return "Data belum cukup untuk analisis. " + strings.Join(unusual.Limitations, " ")
	}
	if len(unusual.Findings) == 0 {
		return "Tidak ada pengeluaran yang menyimpang pada " + unusual.Period.Label + "."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Ada %d kategori yang menyimpang dari pola %d bulan terakhir:",
		len(unusual.Findings), unusual.MonthsAnalyzed)
	for _, f := range unusual.Findings {
		fmt.Fprintf(&b, "\n- **%s**: %s", f.CategoryName, f.Message)
	}
	return b.String()
}

func formatSearchReply(result SearchResult) string {
	if len(result.Items) == 0 {
		return result.Filters.Interpreted + ". Tidak ada transaksi yang cocok."
	}
	var total int64
	for _, item := range result.Items {
		total += item.Amount
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: ditemukan %d transaksi (total Rp%s).",
		result.Filters.Interpreted, len(result.Items), formatRupiahPlain(total))
	limit := min(5, len(result.Items))
	for _, item := range result.Items[:limit] {
		fmt.Fprintf(&b, "\n- **%s** (%s): Rp%s", item.Description, shortISODate(item.OccurredAt), formatRupiahPlain(item.Amount))
	}
	if len(result.Items) > limit {
		fmt.Fprintf(&b, "\n\nMenampilkan %d dari %d hasil di halaman Riwayat.", limit, len(result.Items))
	}
	return b.String()
}

func formatDeleteCandidatesReply(candidates []TransactionDTO) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Ada %d transaksi yang cocok. Sebutkan yang paling tepat berdasarkan deskripsi, nominal, atau tanggalnya:", len(candidates))
	limit := min(5, len(candidates))
	for _, item := range candidates[:limit] {
		fmt.Fprintf(&b, "\n- **%s** (%s): Rp%s", item.Description, shortISODate(item.OccurredAt), formatRupiahPlain(item.Amount))
	}
	return b.String()
}

// cardStatsDigest extracts compact statistical facts from persisted card JSONB
// so AI follow-up answers use saved figures without rendering visual cards.
func cardStatsDigest(raw []byte) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var card Card
	if err := json.Unmarshal(raw, &card); err != nil {
		return ""
	}
	var parts []string
	switch card.Type {
	case "financial_summary":
		if card.Period != nil && card.Summary != nil {
			parts = append(parts, fmt.Sprintf("%s masuk Rp%s keluar Rp%s net Rp%s",
				card.Period.Label, formatRupiahPlain(card.Summary.Income), formatRupiahPlain(card.Summary.Expense), formatRupiahPlain(card.Summary.Net)))
		}
		if len(card.Categories) > 0 {
			cats := make([]string, 0, min(3, len(card.Categories)))
			for _, c := range card.Categories[:min(3, len(card.Categories))] {
				cats = append(cats, fmt.Sprintf("%s Rp%s (%.0f%%)", c.Name, formatRupiahPlain(c.Total), c.Percent*100))
			}
			parts = append(parts, "kategori: "+strings.Join(cats, ", "))
		}
		if len(card.Trend) > 0 {
			start := max(0, len(card.Trend)-3)
			pts := make([]string, 0, len(card.Trend)-start)
			for _, p := range card.Trend[start:] {
				pts = append(pts, fmt.Sprintf("%s:+%s/-%s", p.Month, formatRupiahPlain(p.Income), formatRupiahPlain(p.Expense)))
			}
			parts = append(parts, "tren: "+strings.Join(pts, "; "))
		}
	case "spending_comparison":
		if card.Comparison != nil {
			c := card.Comparison
			parts = append(parts, fmt.Sprintf("%s Rp%s vs %s Rp%s (selisih %s)",
				c.Period.Label, formatRupiahPlain(c.Current.Expense), c.Previous.Label, formatRupiahPlain(c.Prior.Expense), formatSignedRupiahPlain(c.Delta.Expense)))
			deltas := make([]string, 0, min(4, len(c.Categories)))
			for _, cat := range c.Categories[:min(4, len(c.Categories))] {
				deltas = append(deltas, fmt.Sprintf("%s %s", cat.Name, formatSignedRupiahPlain(cat.Delta)))
			}
			if len(deltas) > 0 {
				parts = append(parts, "delta kategori: "+strings.Join(deltas, ", "))
			}
		}
	case "invoice_list":
		if len(card.Invoices) > 0 {
			invs := make([]string, 0, min(5, len(card.Invoices)))
			for _, inv := range card.Invoices[:min(5, len(card.Invoices))] {
				invs = append(invs, fmt.Sprintf("%s(%s) Rp%s jatuh tempo %s", inv.Counterparty, inv.Direction, formatRupiahPlain(inv.Amount), inv.DueDate))
			}
			parts = append(parts, fmt.Sprintf("%d invoice total Rp%s: %s", len(card.Invoices), formatRupiahPlain(card.Amount), strings.Join(invs, "; ")))
		}
	case "cash_flow_forecast":
		if card.Forecast != nil {
			fc := card.Forecast
			parts = append(parts, fmt.Sprintf("%s est masuk Rp%s keluar Rp%s net %s (basis %d bln: rata-rata +Rp%s/-Rp%s, tagihan Rp%s, piutang Rp%s)",
				fc.Period.Label, formatRupiahPlain(fc.EstimatedIncome), formatRupiahPlain(fc.EstimatedExpense), formatSignedRupiahPlain(fc.EstimatedNet),
				fc.MonthsAnalyzed, formatRupiahPlain(fc.BaselineIncome), formatRupiahPlain(fc.BaselineExpense), formatRupiahPlain(fc.ScheduledPayables), formatRupiahPlain(fc.ScheduledReceivables)))
		}
	case "budget_status":
		if card.Budget != nil {
			parts = append(parts, fmt.Sprintf("terpakai Rp%s/Rp%s sisa %s",
				formatRupiahPlain(card.Budget.Spent), formatRupiahPlain(card.Budget.OverallLimit), formatSignedRupiahPlain(card.Budget.Remaining)))
			var over []string
			for _, cat := range card.Budget.Categories {
				if cat.Status == "exceeded" || cat.Status == "warning" {
					over = append(over, fmt.Sprintf("%s Rp%s/Rp%s (%s)", cat.Name, formatRupiahPlain(cat.Spent), formatRupiahPlain(cat.Limit), cat.Status))
				}
			}
			if len(over) > 0 {
				parts = append(parts, "kategori anggaran: "+strings.Join(over, ", "))
			}
		}
		if len(card.Categories) > 0 {
			unb := make([]string, 0, min(4, len(card.Categories)))
			for _, c := range card.Categories[:min(4, len(card.Categories))] {
				unb = append(unb, fmt.Sprintf("%s Rp%s", c.Name, formatRupiahPlain(c.Total)))
			}
			parts = append(parts, "di luar alokasi: "+strings.Join(unb, ", "))
		}
	case "largest_transaction", "historical_search":
		if len(card.Items) > 0 {
			items := make([]string, 0, min(4, len(card.Items)))
			for _, it := range card.Items[:min(4, len(card.Items))] {
				items = append(items, fmt.Sprintf("%s Rp%s (%s)", it.Description, formatRupiahPlain(it.Amount), shortISODate(it.OccurredAt)))
			}
			parts = append(parts, "transaksi: "+strings.Join(items, "; "))
		}
	case "unusual_spending":
		if card.Unusual != nil && len(card.Unusual.Findings) > 0 {
			fs := make([]string, 0, min(4, len(card.Unusual.Findings)))
			for _, f := range card.Unusual.Findings[:min(4, len(card.Unusual.Findings))] {
				fs = append(fs, fmt.Sprintf("%s Rp%s vs median Rp%s", f.CategoryName, formatRupiahPlain(f.CurrentAmount), formatRupiahPlain(f.BaselineMedian)))
			}
			parts = append(parts, "anomali: "+strings.Join(fs, "; "))
		}
	case "account_balance":
		if len(card.Accounts) > 0 {
			accs := make([]string, 0, min(5, len(card.Accounts)))
			for _, a := range card.Accounts[:min(5, len(card.Accounts))] {
				accs = append(accs, fmt.Sprintf("%s Rp%s", a.Name, formatRupiahPlain(a.Balance)))
			}
			parts = append(parts, "saldo: "+strings.Join(accs, ", "))
		}
	}
	return capRunes(strings.Join(parts, " | "), 480)
}

func formatSignedRupiahPlain(v int64) string {
	if v < 0 {
		return "-Rp" + formatRupiahPlain(-v)
	}
	if v > 0 {
		return "+Rp" + formatRupiahPlain(v)
	}
	return "Rp0"
}

func shortISODate(raw string) string {
	if len(raw) >= 10 {
		return raw[:10]
	}
	return raw
}

func capRunes(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + " ..."
}
