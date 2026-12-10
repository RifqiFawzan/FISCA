package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExtractIntentSendsModelParameters(t *testing.T) {
	for _, test := range []struct {
		model      string
		wantParams map[string]any
	}{
		{
			model:      "gpt-6.2-sol",
			wantParams: map[string]any{"reasoning_effort": "low", "max_completion_tokens": float64(2048)},
		},
		{model: "gpt-6.2-astra"},
		{model: "gpt-4o-mini", wantParams: map[string]any{"temperature": 0.1}},
	} {
		t.Run(test.model, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				for _, param := range []string{"temperature", "reasoning_effort", "max_completion_tokens"} {
					got, sent := body[param]
					want, expected := test.wantParams[param]
					if sent != expected || got != want {
						t.Errorf("%s = %v (present: %v), want %v (present: %v)", param, got, sent, want, expected)
					}
				}
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"kind\":\"balance\"}"}}]}`))
			}))
			defer server.Close()

			client := New("test-key", server.URL, "", test.model, "", "", 0)
			intent, err := client.ExtractIntent(context.Background(), "cek saldo", Context{})
			if err != nil || intent.Kind != "balance" {
				t.Fatalf("ExtractIntent() = %q, %v, want balance", intent.Kind, err)
			}
		})
	}
}

func TestParseIntentAcceptsNumericStringsAndWrappedJSON(t *testing.T) {
	tests := []struct {
		name       string
		fields     string
		wantAmount int64
		wantScore  float64
	}{
		{name: "decimal amount", fields: `"amount":25000.0,"confidence":0.9`, wantAmount: 25000, wantScore: 0.9},
		{name: "string amount", fields: `"amount":"25000","confidence":0.9`, wantAmount: 25000, wantScore: 0.9},
		{name: "string confidence", fields: `"amount":25000,"confidence":"0.9"`, wantAmount: 25000, wantScore: 0.9},
		{name: "number confidence", fields: `"amount":25000,"confidence":0.9`, wantAmount: 25000, wantScore: 0.9},
		{name: "wrapped JSON", fields: `"amount":"25000.0","confidence":"0.9"`, wantAmount: 25000, wantScore: 0.9},
		{name: "valid JSON control", fields: `"amount":25000,"confidence":0.9`, wantAmount: 25000, wantScore: 0.9},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			raw := []byte(`{"kind":"create_transaction",` + test.fields + `}`)
			if test.name == "wrapped JSON" {
				raw = []byte(`Model result: {"kind":"create_transaction",` + test.fields + `} done.`)
			}
			intent, err := parseIntent(raw)
			if err != nil {
				t.Fatalf("parseIntent() error = %v", err)
			}
			if intent.Amount != test.wantAmount || intent.Confidence != test.wantScore {
				t.Fatalf("parsed amount/confidence = %d/%.1f, want %d/%.1f",
					intent.Amount, intent.Confidence, test.wantAmount, test.wantScore)
			}
		})
	}
}

func TestParseIntentWithoutJSONObjectReturnsError(t *testing.T) {
	if _, err := parseIntent([]byte("no JSON here")); err == nil {
		t.Fatal("parseIntent() succeeded without a JSON object")
	}
}

func TestExtractIntentPromptUsesUserTimezoneToday(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	utcInstant := time.Date(2026, time.December, 9, 17, 30, 0, 0, time.UTC)

	var systemPrompt string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(body.Messages) > 0 {
			systemPrompt = body.Messages[0].Content
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"kind\":\"spending_summary\"}"}}]}`))
	}))
	defer server.Close()

	client := New("test-key", server.URL, "", "gpt-4o-mini", "", "", 0)
	_, err = client.ExtractIntent(context.Background(), "pengeluaran hari ini", Context{
		Today:    utcInstant.In(loc),
		Timezone: loc.String(),
	})
	if err != nil {
		t.Fatalf("ExtractIntent() error = %v", err)
	}
	if !strings.Contains(systemPrompt, "Hari ini: 2026-12-10 (Asia/Jakarta)") {
		t.Errorf("system prompt missing local today in Asia/Jakarta: got snippet %q", systemPrompt)
	}
}

func TestChatWithToolsSerializesToolsAndParsesCalls(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{
			"choices":[{
				"message":{
					"role":"assistant",
					"content":null,
					"tool_calls":[{
						"id":"tc_1",
						"type":"function",
						"function":{"name":"get_expense_summary","arguments":"{\"from\":\"2026-12-09\",\"to\":\"2026-12-09\"}"}
					}]
				}
			}]
		}`))
	}))
	defer server.Close()

	client := New("test-key", server.URL, "", "gpt-4o-mini", "", "sess-1", 0)
	resp, err := client.ChatWithTools(context.Background(), ToolChatRequest{
		Messages: []ToolMessage{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "pengeluaran kemarin"},
			{Role: "tool", ToolCallID: "prev_1", Content: `{"ok":true}`},
		},
		Tools: []ToolDefinition{
			{
				Type: "function",
				Function: ToolFunctionDef{
					Name:        "get_expense_summary",
					Description: "Ringkasan pengeluaran",
					Parameters: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"from": map[string]any{"type": "string"},
							"to":   map[string]any{"type": "string"},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("ChatWithTools() error = %v", err)
	}
	if captured["tool_choice"] != "required" {
		t.Errorf("tool_choice = %v, want required", captured["tool_choice"])
	}
	temp, hasTemp := captured["temperature"]
	if !hasTemp || temp != 0.0 {
		t.Errorf("temperature = %v (present: %v), want 0", temp, hasTemp)
	}
	msgs, ok := captured["messages"].([]any)
	if !ok || len(msgs) != 3 {
		t.Fatalf("messages = %#v, want 3 messages", captured["messages"])
	}
	toolMsg, ok := msgs[2].(map[string]any)
	if !ok || toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "prev_1" {
		t.Errorf("tool message = %#v, want role tool and tool_call_id prev_1", msgs[2])
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "tc_1" || resp.ToolCalls[0].Function.Name != "get_expense_summary" {
		t.Fatalf("ToolCalls = %+v, want tc_1 get_expense_summary", resp.ToolCalls)
	}
	if resp.Message.Role != "assistant" || len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("Message = %+v, want assistant with 1 tool call", resp.Message)
	}
}

func TestChatWithToolsGPT62SolParams(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"finish","arguments":"{}"}}]}}]}`))
	}))
	defer server.Close()

	client := New("test-key", server.URL, "", "gpt-6.2-sol", "", "", 0)
	resp, err := client.ChatWithTools(context.Background(), ToolChatRequest{
		Messages: []ToolMessage{{Role: "user", Content: "hi"}},
		Tools:    []ToolDefinition{{Type: "function", Function: ToolFunctionDef{Name: "finish", Parameters: map[string]any{"type": "object"}}}},
	})
	if err != nil {
		t.Fatalf("ChatWithTools() error = %v", err)
	}
	if _, hasTemp := captured["temperature"]; hasTemp {
		t.Errorf("gpt-6.2-sol should omit temperature, got %v", captured["temperature"])
	}
	if captured["reasoning_effort"] != "low" || captured["max_completion_tokens"] != float64(2048) {
		t.Errorf("gpt-6.2-sol params = effort:%v max:%v, want low/2048", captured["reasoning_effort"], captured["max_completion_tokens"])
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "call_1" || resp.ToolCalls[0].Type != "function" {
		t.Errorf("normalized tool call = %+v, want id=call_1 type=function", resp.ToolCalls)
	}
}
