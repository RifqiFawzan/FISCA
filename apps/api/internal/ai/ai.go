// Package ai is the only place that talks to a language model (plan.md §9).
//
// The model chooses typed tools and returns text via ChatWithTools, while the
// service validates every argument and renders money and dates deterministically.
// When OPENAI_API_KEY is absent the assistant falls back to local heuristics.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// ErrUnavailable means no API key is configured.
var ErrUnavailable = errors.New("ai unavailable")

// Intent is the structured meaning of one user message.
type Intent struct {
	Kind         string  `json:"kind"` // create_transaction | spending_summary | spending_comparison | largest_transactions | unusual_spending | search | budget_status | proposal | unpaid_invoices | cash_flow_forecast | consultation | balance | delete_transaction | unknown
	Type         string  `json:"type"`
	Amount       int64   `json:"amount"`
	Description  string  `json:"description"`
	CategoryName string  `json:"categoryName"`
	Items        []Item  `json:"items"`
	AccountName  string  `json:"accountName"`
	Period       string  `json:"period"`
	Query        string  `json:"query"`
	Answer       string  `json:"answer"`   // jawaban natural untuk kind=consultation
	WithCard     bool    `json:"withCard"` // true: simpan snapshot financial_summary sebagai konteks statistik internal
	Rationale    string  `json:"rationale"`
	Confidence   float64 `json:"confidence"`
}

// Item is one transaction in a multi-transaction intent.
type Item struct {
	Type         string `json:"type"`
	Amount       int64  `json:"amount"`
	Description  string `json:"description"`
	CategoryName string `json:"categoryName"`
}

// Client is a minimal OpenAI REST client (chat completions + transcriptions).
type Client struct {
	APIKey string
	// BaseURL serves chat completions. STTBaseURL, when set, serves only the
	// transcription endpoint so a local speech-to-text server can be used
	// alongside a hosted chat model.
	BaseURL        string
	STTBaseURL     string
	STTAPIKey      string
	Model          string
	FallbackModels []string
	STT            string
	// SessionID is sent as x-opencode-session. OpenCode Go requires a stable
	// session id for routing and prompt caching (console docs, "Where can I
	// use it"); a fixed per-deployment value satisfies the requirement.
	SessionID string
	Timeout   time.Duration
	HTTP      *http.Client
}

// New builds a Client. An empty key yields a client that reports Available()
// false and never makes network calls, unless sttBaseURL points at a local
// transcription server, which needs no key to run.
func New(apiKey, baseURL, sttBaseURL, model, stt, sessionID string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &Client{
		APIKey:     strings.TrimSpace(apiKey),
		BaseURL:    strings.TrimRight(baseURL, "/"),
		STTBaseURL: strings.TrimRight(sttBaseURL, "/"),
		Model:      model,
		STT:        stt,
		SessionID:  strings.TrimSpace(sessionID),
		Timeout:    timeout,
		HTTP:       &http.Client{Timeout: timeout},
	}
}

// Available reports whether the client can call the API.
func (c *Client) Available() bool { return c != nil && c.APIKey != "" }

// WithFallbackModels configures ordered fallback models used when a primary
// model fails with a retryable provider error (429/503).
func (c *Client) WithFallbackModels(models ...string) *Client {
	if c == nil {
		return nil
	}
	cleaned := make([]string, 0, len(models))
	for _, m := range models {
		if trimmed := strings.TrimSpace(m); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	c.FallbackModels = cleaned
	return c
}

func (c *Client) candidateModels() []string {
	candidates := make([]string, 0, 1+len(c.FallbackModels))
	seen := make(map[string]struct{}, 1+len(c.FallbackModels))
	add := func(m string) {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		candidates = append(candidates, trimmed)
	}
	add(c.Model)
	for _, m := range c.FallbackModels {
		add(m)
	}
	if len(candidates) == 0 {
		return []string{c.Model}
	}
	return candidates
}

// WithSTTAPIKey configures a dedicated API key for /audio/transcriptions so
// chat and STT can target different providers (for example OpenCode Go + Groq).
func (c *Client) WithSTTAPIKey(apiKey string) *Client {
	if c == nil {
		return nil
	}
	c.STTAPIKey = strings.TrimSpace(apiKey)
	return c
}

// STTAvailable reports whether transcription can be attempted. A configured
// local speech-to-text server needs no key, so it counts on its own.
func (c *Client) STTAvailable() bool {
	return c != nil && (c.STTBaseURL != "" || c.STTAPIKey != "" || c.APIKey != "")
}

type chatError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

// ProviderError represents a non-2xx HTTP response from the AI provider.
type ProviderError struct {
	StatusCode int
	Message    string
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("ai provider %d: %s", e.StatusCode, e.Message)
}

func shouldFallbackModel(err error) bool {
	var pe *ProviderError
	if !errors.As(err, &pe) {
		return false
	}
	return pe.StatusCode == http.StatusTooManyRequests || pe.StatusCode == http.StatusServiceUnavailable
}

func isGeminiThinkingModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return m == "gemini-flash-latest" ||
		m == "gemini-pro-latest" ||
		strings.HasPrefix(m, "gemini-2.5-") ||
		strings.HasPrefix(m, "gemini-3")
}

func modelCompletionParams(model string, defaultTemp float64) (temperature *float64, reasoningEffort string, maxCompletionTokens int) {
	switch {
	case model == "gpt-6.2-sol":
		return nil, "low", 2048
	case isGeminiThinkingModel(model):
		t := defaultTemp
		return &t, "low", 0
	case !strings.HasPrefix(model, "gpt-6.2-"):
		t := defaultTemp
		return &t, "", 0
	default:
		return nil, "", 0
	}
}

func (c *Client) doChatCompletion(ctx context.Context, body any) ([]byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	// OpenCode Go mewajibkan klien mengenali dirinya sendiri (bukan UA bawaan
	// Go HTTP) dan mengirim session id yang stabil; header ini tidak berpengaruh
	// pada endpoint OpenAI-compatible lain.
	req.Header.Set("User-Agent", "fisca-assistant/1.0")
	if c.SessionID != "" {
		req.Header.Set("x-opencode-session", c.SessionID)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ai request: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 300 {
		return nil, &ProviderError{StatusCode: resp.StatusCode, Message: extractProviderErrorMessage(data)}
	}
	return data, nil
}

func extractProviderErrorMessage(data []byte) string {
	var single struct {
		Error *chatError `json:"error"`
	}
	if err := json.Unmarshal(data, &single); err == nil && single.Error != nil {
		if msg := strings.TrimSpace(single.Error.Message); msg != "" {
			return msg
		}
	}

	var many []struct {
		Error *chatError `json:"error"`
	}
	if err := json.Unmarshal(data, &many); err == nil {
		for _, item := range many {
			if item.Error != nil {
				if msg := strings.TrimSpace(item.Error.Message); msg != "" {
					return msg
				}
			}
		}
	}

	collapsed := strings.Join(strings.Fields(string(data)), " ")
	if collapsed == "" {
		return "ai provider error"
	}
	if runes := []rune(collapsed); len(runes) > 240 {
		return string(runes[:240]) + " ..."
	}
	return collapsed
}

// Transcribe sends audio to the transcription endpoint and returns the text.
//
// The endpoint is OpenAI's /audio/transcriptions contract, so any
// OpenAI-compatible server works. STTBaseURL redirects this call alone, which
// lets chat stay on a hosted model while audio is transcribed locally.
func (c *Client) Transcribe(ctx context.Context, filename string, audio io.Reader) (string, error) {
	base := c.BaseURL
	if c.STTBaseURL != "" {
		base = c.STTBaseURL
	} else if !c.Available() && c.STTAPIKey == "" {
		return "", ErrUnavailable
	}
	if base == "" {
		return "", ErrUnavailable
	}
	if filename == "" {
		filename = "audio.webm"
	}

	buf := &bytes.Buffer{}
	writer := multipart.NewWriter(buf)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(part, io.LimitReader(audio, 25<<20)); err != nil {
		return "", err
	}
	_ = writer.WriteField("model", c.STT)
	_ = writer.WriteField("language", "id")
	if err := writer.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/audio/transcriptions", buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("User-Agent", "fisca-assistant/1.0")
	sttKey := c.STTAPIKey
	if sttKey == "" {
		sttKey = c.APIKey
	}
	if sttKey != "" {
		req.Header.Set("Authorization", "Bearer "+sttKey)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("transcription request: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("transcription provider %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("parse transcription: %w", err)
	}
	return strings.TrimSpace(out.Text), nil
}
