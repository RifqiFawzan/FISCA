package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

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

var explicitISODateRe = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)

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

type readToolStore interface {
	ListCategories(ctx context.Context) ([]CategoryDTO, error)
	ExpenseSummary(ctx context.Context, r period.Range, dr period.DateRange, category *CategoryDTO) (toolExpenseSummary, error)
	ListTransactions(ctx context.Context, r period.Range, dr period.DateRange, category *CategoryDTO, limit int) ([]TransactionDTO, error)
}

type serviceReadToolStore struct {
	s      *Service
	q      *generated.Queries
	userID uuid.UUID
}

func (st serviceReadToolStore) ListCategories(ctx context.Context) ([]CategoryDTO, error) {
	return st.s.ListCategories(ctx, st.q, st.userID, "")
}

func (st serviceReadToolStore) ExpenseSummary(ctx context.Context, r period.Range, _ period.DateRange, category *CategoryDTO) (toolExpenseSummary, error) {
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

func (st serviceReadToolStore) ListTransactions(ctx context.Context, _ period.Range, dr period.DateRange, category *CategoryDTO, limit int) ([]TransactionDTO, error) {
	in := ListTransactionsInput{
		Period: dr.PeriodKey(),
		Limit:  limit,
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

type toolResultEntry struct {
	ID           string
	Kind         string // "expense_summary" | "transaction_list"
	Summary      *toolExpenseSummary
	Transactions *toolTransactionList
}

type toolTurnContext struct {
	UserID           uuid.UUID
	Today            string
	Timezone         string
	Now              time.Time
	Loc              *time.Location
	CurrentText      string
	RequestText      string
	FollowUp         bool
	Observed         map[string]TransactionDTO
	Results          map[string]toolResultEntry
	ReadCalls        int
	nextID           int
	categories       []CategoryDTO
	categoriesLoaded bool
}

func newToolTurnContext(userID uuid.UUID, now time.Time, loc *time.Location, requestText string, categories []CategoryDTO) *toolTurnContext {
	if loc == nil {
		loc = period.Location("")
	}
	ctx := &toolTurnContext{
		UserID:      userID,
		Today:       period.TodayIn(now, loc),
		Timezone:    loc.String(),
		Now:         now,
		Loc:         loc,
		CurrentText: requestText,
		RequestText: requestText,
		Observed:    make(map[string]TransactionDTO),
		Results:     make(map[string]toolResultEntry),
	}
	if categories != nil {
		ctx.categories = categories
		ctx.categoriesLoaded = true
	}
	return ctx
}

func (t *toolTurnContext) record(entry toolResultEntry) string {
	t.nextID++
	id := "res_" + strconv.Itoa(t.nextID)
	entry.ID = id
	t.Results[id] = entry
	return id
}

func (t *toolTurnContext) loadCategories(ctx context.Context, store readToolStore) ([]CategoryDTO, error) {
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
) (toolLoopOutcome, bool, error) {
	if s.AI == nil || !s.AI.Available() || isNonReadToolIntent(text) {
		return toolLoopOutcome{}, false, nil
	}
	if !conversationID.Valid && !isReadToolDataQuestion(text) {
		return toolLoopOutcome{}, false, nil
	}

	readQ := s.poolOr(q)
	var (
		loc        = period.Location("")
		categories []CategoryDTO
		convRows   []generated.AssistantMessage
	)
	_ = s.runParallel(ctx, readQ,
		func(gctx context.Context) error {
			loc = s.location(gctx, readQ, userID)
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
	useLoop, isFollowUp := shouldRouteToReadToolLoop(text, merged, lastTurnUsedReadTool, now, loc, categories)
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
	tctx.CurrentText = text
	tctx.FollowUp = isFollowUp
	store := serviceReadToolStore{s: s, q: readQ, userID: userID}
	outcome, err := runReadToolLoop(aiCtx, s.AI, store, tctx, toolHistory)
	return outcome, true, err
}

func readToolDefinitions() []ai.ToolDefinition {
	return []ai.ToolDefinition{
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
				Description: "Mengambil daftar transaksi nyata pada rentang tanggal YYYY-MM-DD (inklusif), opsional disaring per kategori dan batas baris.",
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
							"description": "Nama kategori opsional.",
						},
						"limit": map[string]any{
							"type":        "integer",
							"description": "Jumlah maksimum baris (1 sampai 50, default 20).",
						},
					},
					"required": []string{"from", "to"},
				},
			},
		},
		{
			Type: "function",
			Function: ai.ToolFunctionDef{
				Name:        "finish",
				Description: "Akhiri giliran dan pilih resultIds hasil tool giliran ini untuk ditampilkan, atau isi askUser jika periode/kategori perlu diklarifikasi.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"resultIds": map[string]any{
							"type":        "array",
							"items":       map[string]any{"type": "string"},
							"description": "Daftar resultId yang diperoleh dari tool baca pada giliran ini.",
						},
						"note": map[string]any{
							"type":        "string",
							"description": "Kalimat pengantar singkat tanpa angka, nominal rupiah, atau tanggal.",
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
	}
}

func readToolSystemPrompt(today, tz string, categories []CategoryDTO) string {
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
	return fmt.Sprintf(`Kamu asisten keuangan Fisca. Hari ini: %s (%s).

Aturan:
- Untuk pertanyaan tentang data, SELALU panggil tool baca dulu.
- Gunakan rentang tanggal persis seperti yang diminta user. Jika tool menolak rentang, panggil ulang segera dengan rentang dari alasan penolakan.
- Jika tanggal atau kategori tidak jelas atau ambigu, isi finish.askUser dengan satu pertanyaan singkat.
- Akhiri SELALU dengan finish. resultIds hanya dari hasil tool giliran ini.
- Di finish.note jangan tulis angka, nominal, atau tanggal. Program yang menampilkannya.
- Pertanyaan lanjutan mewarisi filter dari giliran sebelumnya kecuali user mengganti.

Kategori pengguna: %s`, today, tz, catLine)
}

func buildToolLoopMessages(tctx *toolTurnContext, history []ai.ToolMessage, cats []CategoryDTO) []ai.ToolMessage {
	messages := make([]ai.ToolMessage, 0, len(history)+2)
	messages = append(messages, ai.ToolMessage{
		Role:    "system",
		Content: readToolSystemPrompt(tctx.Today, tctx.Timezone, cats),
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
			copy(copied.ToolCalls, m.ToolCalls)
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

type listTxToolArgs struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Category string `json:"category"`
	Limit    int    `json:"limit"`
}

type finishToolArgs struct {
	ResultIDs []string `json:"resultIds"`
	Note      string   `json:"note"`
	AskUser   string   `json:"askUser"`
}

func runReadToolLoop(
	ctx context.Context,
	caller toolCaller,
	store readToolStore,
	tctx *toolTurnContext,
	history []ai.ToolMessage,
) (toolLoopOutcome, error) {
	if caller == nil || !caller.Available() {
		return toolLoopOutcome{}, ai.ErrUnavailable
	}
	cats, _ := tctx.loadCategories(ctx, store)
	messages := buildToolLoopMessages(tctx, history, cats)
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

		// Queue any follow-up user reminder until every tool_call_id has a matching
		// tool role message so the OpenAI conversation sequence remains valid.
		var pendingUserReminder string

		for _, tc := range resp.ToolCalls {
			switch tc.Function.Name {
			case "get_expense_summary":
				content, rejected, execErr := executeGetExpenseSummary(ctx, store, tctx, tc.Function.Arguments)
				if execErr != nil {
					return toolLoopOutcome{}, execErr
				}
				if rejected {
					trace = append(trace, "tool:get_expense_summary:rejected")
				} else {
					trace = append(trace, "tool:get_expense_summary")
				}
				messages = append(messages, ai.ToolMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    content,
				})
			case "list_transactions":
				content, rejected, execErr := executeListTransactions(ctx, store, tctx, tc.Function.Arguments)
				if execErr != nil {
					return toolLoopOutcome{}, execErr
				}
				if rejected {
					trace = append(trace, "tool:list_transactions:rejected")
				} else {
					trace = append(trace, "tool:list_transactions")
				}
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

	reply, card := finalizeToolOutcome(tctx, finalFinish)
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
		if period.ParseDatePhrase(current, tctx.Now, tctx.Loc).Status == period.PhraseMatched ||
			explicitISODateRe.MatchString(current) {
			return current
		}
	}
	return tctx.RequestText
}

func shouldRequireReadRetry(tctx *toolTurnContext, args finishToolArgs, guardRetries int) bool {
	if guardRetries >= maxReadGuardRetries || tctx.ReadCalls > 0 {
		return false
	}
	if !tctx.FollowUp && !looksLikeDataQuestion(tctx.RequestText) {
		return false
	}
	if strings.TrimSpace(args.AskUser) != "" {
		phrase := period.ParseDatePhrase(dateCheckSourceText(tctx), tctx.Now, tctx.Loc)
		if phrase.Status != period.PhraseMatched {
			return false
		}
	}
	return true
}

func prepareReadToolQuery(
	ctx context.Context,
	store readToolStore,
	tctx *toolTurnContext,
	from, to, categoryName string,
	expenseOnly bool,
) (period.DateRange, period.Range, *CategoryDTO, string, error) {
	tctx.ReadCalls++

	dr := period.DateRange{
		From: strings.TrimSpace(from),
		To:   strings.TrimSpace(to),
	}
	if ok, reason := period.CheckDateRange(dr, dateCheckSourceText(tctx), tctx.Now, tctx.Loc); !ok {
		return period.DateRange{}, period.Range{}, nil, reason, nil
	}

	r, err := period.Parse(dr.PeriodKey(), tctx.Loc, tctx.Now)
	if err != nil {
		return period.DateRange{}, period.Range{}, nil, "Rentang tanggal tidak valid.", nil
	}

	var resolvedCat *CategoryDTO
	if trimmedCat := strings.TrimSpace(categoryName); trimmedCat != "" {
		cats, catErr := tctx.loadCategories(ctx, store)
		if catErr != nil {
			return period.DateRange{}, period.Range{}, nil, "", catErr
		}
		cat, ok, reason := resolveToolCategory(cats, trimmedCat, expenseOnly)
		if !ok {
			return period.DateRange{}, period.Range{}, nil, reason, nil
		}
		resolvedCat = &cat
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
	store readToolStore,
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
	store readToolStore,
	tctx *toolTurnContext,
	rawArgs string,
) (string, bool, error) {
	var args listTxToolArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return mustJSON(map[string]any{"ok": false, "reason": "Argumen JSON tidak valid."}), true, nil
	}

	dr, r, cat, rejectReason, err := prepareReadToolQuery(ctx, store, tctx, args.From, args.To, args.Category, false)
	if err != nil {
		return "", false, err
	}
	if rejectReason != "" {
		return mustJSON(map[string]any{"ok": false, "reason": rejectReason}), true, nil
	}

	limit := args.Limit
	if limit <= 0 {
		limit = defaultToolTxLimit
	}
	if limit > maxToolTxLimit {
		limit = maxToolTxLimit
	}

	items, err := store.ListTransactions(ctx, r, dr, cat, limit)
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
	pDTO := periodDTO(r)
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
		"from":     dr.From,
		"to":       dr.To,
		"category": catName,
		"count":    len(items),
		"items":    compact,
	}), false, nil
}

func finalizeToolOutcome(tctx *toolTurnContext, finish finishToolArgs) (string, Card) {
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
		msg := "Maaf, saya belum menemukan datanya. Bisa sebutkan periode dan kategorinya?"
		return msg, Card{
			Type:       "clarification",
			Title:      "Data belum ditemukan",
			Body:       msg,
			NeedsReply: true,
		}
	}

	sections := make([]string, 0, len(validIDs)+1)
	if note := sanitizeFinishNote(finish.Note); note != "" {
		sections = append(sections, note)
	}

	var card Card
	for _, id := range validIDs {
		rendered, c := renderToolResult(tctx.Results[id])
		if rendered != "" {
			sections = append(sections, rendered)
		}
		card = c
	}

	return strings.Join(sections, "\n\n"), card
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
	default:
		return "", Card{}
	}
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

// isNonReadToolIntent filters out explicit writes, edits, and intents still
// owned by specialized handlers rather than the read-only tool loop.
func isNonReadToolIntent(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" || isUpcomingSpendingAdvice(text) {
		return true
	}
	for _, excluded := range []string{
		"hapus", "buang", "hilangkan", "batalkan",
		"mutasi", "rekonsiliasi",
		"invoice", "faktur", "piutang", "jatuh tempo", "belum dibayar", "belum lunas", "tagihan",
		"estimasi", "proyeksi", "prediksi", "perkiraan", "forecast", "cash flow", "arus kas",
		"saldo",
		"budget", "anggaran",
		"mengapa", "kenapa", "penyebab", "banding", "naik", "meningkat", "turun", "melonjak",
		"paling besar", "termahal", "terbesar",
		"tidak biasa", "menyimpang", "aneh", "unusual", "anomali",
		"boros", "wajar", "saran", "menurutmu", "sebaiknya", "tips", "investasi", "dana darurat",
	} {
		if strings.Contains(lower, excluded) {
			return true
		}
	}
	if strings.Contains(lower, "bagaimana") && !strings.HasPrefix(lower, "bagaimana dengan ") {
		return true
	}
	if strings.Contains(lower, "gimana") && !strings.HasPrefix(lower, "gimana kalau ") && !strings.HasPrefix(lower, "gimana dengan ") {
		return true
	}

	words := wordSet(lower)
	if strings.Contains(lower, "bulan depan") && hasAnyWord(words, "keuangan", "pengeluaran", "pemasukan") {
		return true
	}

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
	if strings.Contains(lower, "cari ") && !strings.Contains(lower, "pengeluaran") {
		return true
	}
	return false
}

// isReadToolDataQuestion selects questions answered by Step 2's two read tools
// (expense summaries and transaction lists), leaving creates, edits, forecasts,
// invoices, budgets, comparisons, and consultations on their dedicated handlers.
func isReadToolDataQuestion(text string) bool {
	if isNonReadToolIntent(text) {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(text))
	words := wordSet(lower)

	if containsAny(lower, "pengeluaran", "ringkasan", "summary") {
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
	if isNonReadToolIntent(text) {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if period.ParseDatePhrase(trimmed, now, loc).Status != period.PhraseNone || explicitISODateRe.MatchString(trimmed) {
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

func shouldRouteToReadToolLoop(
	text string,
	mergedRequestText string,
	lastTurnUsedReadTool bool,
	now time.Time,
	loc *time.Location,
	categories []CategoryDTO,
) (useLoop bool, isFollowUp bool) {
	if isNonReadToolIntent(text) {
		return false, false
	}
	if isReadToolDataQuestion(text) {
		return true, false
	}
	if mergedRequestText != text && isReadToolDataQuestion(mergedRequestText) {
		return true, true
	}
	if lastTurnUsedReadTool && isReadToolFollowUp(text, now, loc, categories) {
		return true, true
	}
	return false, false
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
