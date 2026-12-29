package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatWithToolsSendsModelParameters(t *testing.T) {
	for _, test := range []struct {
		model      string
		wantParams map[string]any
	}{
		{
			model:      "gpt-6.2-sol",
			wantParams: map[string]any{"reasoning_effort": "low", "max_completion_tokens": float64(2048)},
		},
		{
			model:      "gemini-flash-latest",
			wantParams: map[string]any{"temperature": 0.0, "reasoning_effort": "low"},
		},
		{
			model:      "gemini-3.5-flash-lite",
			wantParams: map[string]any{"temperature": 0.0, "reasoning_effort": "low"},
		},
		{
			model:      "gemini-3.1-flash-lite",
			wantParams: map[string]any{"temperature": 0.0, "reasoning_effort": "low"},
		},
		{model: "gemini-2.0-flash", wantParams: map[string]any{"temperature": 0.0}},
		{model: "gpt-6.2-astra"},
		{model: "gpt-4o-mini", wantParams: map[string]any{"temperature": 0.0}},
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
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_1","type":"function","function":{"name":"finish","arguments":"{}"}}]}}]}`))
			}))
			defer server.Close()

			client := New("test-key", server.URL, "", test.model, "", "", 0)
			resp, err := client.ChatWithTools(context.Background(), ToolChatRequest{
				Messages: []ToolMessage{{Role: "user", Content: "cek saldo"}},
				Tools:    []ToolDefinition{{Type: "function", Function: ToolFunctionDef{Name: "finish", Parameters: map[string]any{"type": "object"}}}},
			})
			if err != nil || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != "finish" {
				t.Fatalf("ChatWithTools() = %+v, %v, want 1 finish tool call", resp.ToolCalls, err)
			}
		})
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

func TestChatWithToolsPreservesExtraContentAndParsesArrayErrors(t *testing.T) {
	t.Run("round-trip extra_content", func(t *testing.T) {
		var step2Payload map[string]any
		callCount := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request %d: %v", callCount, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if callCount == 1 {
				_, _ = w.Write([]byte(`{
					"choices":[{
						"message":{
							"role":"assistant",
							"content":"",
							"tool_calls":[
								{
									"id":"tc_sig",
									"type":"function",
									"extra_content":{"google":{"thought_signature":"sig-123"}},
									"function":{"name":"list_transactions","arguments":"{\"query\":\"fossil\"}"}
								},
								{
									"id":"tc_null",
									"type":"function",
									"extra_content":null,
									"function":{"name":"list_transactions","arguments":"{\"query\":\"kopi\"}"}
								}
							]
						}
					}]
				}`))
				return
			}
			step2Payload = body
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_done","type":"function","function":{"name":"finish","arguments":"{\"resultIds\":[],\"note\":\"ok\"}"}}]}}]}`))
		}))
		defer server.Close()

		client := New("test-key", server.URL, "", "gemini-flash-latest", "", "", 0)
		tools := []ToolDefinition{{
			Type:     "function",
			Function: ToolFunctionDef{Name: "list_transactions", Parameters: map[string]any{"type": "object"}},
		}}

		resp1, err := client.ChatWithTools(context.Background(), ToolChatRequest{
			Messages: []ToolMessage{{Role: "user", Content: "cek fossil"}},
			Tools:    tools,
		})
		if err != nil {
			t.Fatalf("step 1 ChatWithTools() error = %v", err)
		}
		if len(resp1.ToolCalls) != 2 {
			t.Fatalf("step 1 ToolCalls len = %d, want 2", len(resp1.ToolCalls))
		}
		if got := string(resp1.ToolCalls[0].ExtraContent); !strings.Contains(got, `"thought_signature":"sig-123"`) {
			t.Fatalf("step 1 ExtraContent = %q, want sig-123", got)
		}
		if resp1.ToolCalls[1].ExtraContent != nil {
			t.Fatalf("step 1 null ExtraContent = %q, want nil", string(resp1.ToolCalls[1].ExtraContent))
		}

		_, err = client.ChatWithTools(context.Background(), ToolChatRequest{
			Messages: []ToolMessage{
				{Role: "user", Content: "cek fossil"},
				resp1.Message,
				{Role: "tool", ToolCallID: "tc_sig", Content: `{"ok":true}`},
				{Role: "tool", ToolCallID: "tc_null", Content: `{"ok":true}`},
			},
			Tools: tools,
		})
		if err != nil {
			t.Fatalf("step 2 ChatWithTools() error = %v", err)
		}

		msgs, ok := step2Payload["messages"].([]any)
		if !ok || len(msgs) < 2 {
			t.Fatalf("step 2 messages = %#v", step2Payload["messages"])
		}
		assistantMsg, ok := msgs[1].(map[string]any)
		if !ok {
			t.Fatalf("step 2 assistantMsg = %#v", msgs[1])
		}
		rawCalls, ok := assistantMsg["tool_calls"].([]any)
		if !ok || len(rawCalls) != 2 {
			t.Fatalf("step 2 tool_calls = %#v", assistantMsg["tool_calls"])
		}
		tc0 := rawCalls[0].(map[string]any)
		extra, ok := tc0["extra_content"].(map[string]any)
		if !ok {
			t.Fatalf("step 2 tc0 missing extra_content: %#v", tc0)
		}
		googleExtra, _ := extra["google"].(map[string]any)
		if googleExtra["thought_signature"] != "sig-123" {
			t.Errorf("step 2 thought_signature = %v, want sig-123", googleExtra["thought_signature"])
		}
		tc1 := rawCalls[1].(map[string]any)
		if _, present := tc1["extra_content"]; present {
			t.Errorf("step 2 tc1 should omit null extra_content, got %#v", tc1["extra_content"])
		}
	})

	t.Run("gemini array error and plain fallback", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
			want string
		}{
			{
				name: "gemini array error",
				body: `[{"error":{"code":400,"message":"Function call is missing a thought_signature","status":"INVALID_ARGUMENT"}}]`,
				want: "ai provider 400: Function call is missing a thought_signature",
			},
			{
				name: "raw text fallback",
				body: "bad gateway\nupstream timeout",
				want: "ai provider 400: bad gateway upstream timeout",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer server.Close()

				client := New("test-key", server.URL, "", "gemini-flash-latest", "", "", 0)
				_, err := client.ChatWithTools(context.Background(), ToolChatRequest{
					Messages: []ToolMessage{{Role: "user", Content: "hi"}},
					Tools:    []ToolDefinition{{Type: "function", Function: ToolFunctionDef{Name: "finish", Parameters: map[string]any{"type": "object"}}}},
				})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want substring %q", err, tc.want)
				}
			})
		}
	})
}

func TestChatWithToolsFallbackModels(t *testing.T) {
	finishTool := []ToolDefinition{{
		Type:     "function",
		Function: ToolFunctionDef{Name: "finish", Parameters: map[string]any{"type": "object"}},
	}}
	finishBody := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_ok","type":"function","function":{"name":"finish","arguments":"{}"}}]}}]}`

	t.Run("429 falls back and recomputes completion params", func(t *testing.T) {
		for _, tc := range []struct {
			name            string
			fallback        string
			wantReasoning   bool
			wantReasoningTo string
		}{
			{
				name:          "gemini-3.5-flash-lite to gemini-2.0-flash omits reasoning_effort",
				fallback:      "gemini-2.0-flash",
				wantReasoning: false,
			},
			{
				name:            "gemini-3.5-flash-lite to gemini-3.1-flash-lite sends reasoning_effort low",
				fallback:        "gemini-3.1-flash-lite",
				wantReasoning:   true,
				wantReasoningTo: "low",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var seenModels []string
				var retryBody map[string]any
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode request: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					model, _ := body["model"].(string)
					seenModels = append(seenModels, model)
					if len(seenModels) == 1 {
						w.WriteHeader(http.StatusTooManyRequests)
						_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded"}}`))
						return
					}
					retryBody = body
					_, _ = w.Write([]byte(finishBody))
				}))
				defer server.Close()

				client := New("test-key", server.URL, "", "gemini-3.5-flash-lite", "", "", 0).
					WithFallbackModels(tc.fallback)
				resp, err := client.ChatWithTools(context.Background(), ToolChatRequest{
					Messages: []ToolMessage{{Role: "user", Content: "halo"}},
					Tools:    finishTool,
				})
				if err != nil {
					t.Fatalf("ChatWithTools() error = %v", err)
				}
				if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "tc_ok" {
					t.Fatalf("ToolCalls = %+v, want tc_ok", resp.ToolCalls)
				}
				if len(seenModels) != 2 || seenModels[0] != "gemini-3.5-flash-lite" || seenModels[1] != tc.fallback {
					t.Fatalf("seenModels = %v, want [gemini-3.5-flash-lite %s]", seenModels, tc.fallback)
				}
				gotEffort, hasEffort := retryBody["reasoning_effort"]
				if hasEffort != tc.wantReasoning || (tc.wantReasoning && gotEffort != tc.wantReasoningTo) {
					t.Errorf("retry reasoning_effort = %v (present: %v), want %q (present: %v)", gotEffort, hasEffort, tc.wantReasoningTo, tc.wantReasoning)
				}
			})
		}
	})

	t.Run("503 falls back and succeeds", func(t *testing.T) {
		var seenModels []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			model, _ := body["model"].(string)
			seenModels = append(seenModels, model)
			if len(seenModels) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"service unavailable"}}`))
				return
			}
			_, _ = w.Write([]byte(finishBody))
		}))
		defer server.Close()

		client := New("test-key", server.URL, "", "gemini-3.5-flash-lite", "", "", 0).
			WithFallbackModels("gemini-3.1-flash-lite")
		resp, err := client.ChatWithTools(context.Background(), ToolChatRequest{
			Messages: []ToolMessage{{Role: "user", Content: "halo"}},
			Tools:    finishTool,
		})
		if err != nil {
			t.Fatalf("ChatWithTools() error = %v", err)
		}
		if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "tc_ok" {
			t.Fatalf("ToolCalls = %+v, want tc_ok", resp.ToolCalls)
		}
		if len(seenModels) != 2 || seenModels[0] != "gemini-3.5-flash-lite" || seenModels[1] != "gemini-3.1-flash-lite" {
			t.Fatalf("seenModels = %v, want [gemini-3.5-flash-lite gemini-3.1-flash-lite]", seenModels)
		}
	})

	t.Run("400 does not retry fallback", func(t *testing.T) {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"bad schema"}}`))
		}))
		defer server.Close()

		client := New("test-key", server.URL, "", "gemini-3.5-flash-lite", "", "", 0).
			WithFallbackModels("gemini-3.1-flash-lite")
		_, err := client.ChatWithTools(context.Background(), ToolChatRequest{
			Messages: []ToolMessage{{Role: "user", Content: "halo"}},
			Tools:    finishTool,
		})
		if err == nil || !strings.Contains(err.Error(), "ai provider 400: bad schema") {
			t.Fatalf("err = %v, want ai provider 400: bad schema", err)
		}
		if requests != 1 {
			t.Errorf("requests = %d, want 1", requests)
		}
	})

	t.Run("all models 429 returns final error", func(t *testing.T) {
		var seenModels []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			model, _ := body["model"].(string)
			seenModels = append(seenModels, model)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"quota exhausted for ` + model + `"}}`))
		}))
		defer server.Close()

		client := New("test-key", server.URL, "", "gemini-3.5-flash-lite", "", "", 0).
			WithFallbackModels("gemini-3.1-flash-lite")
		_, err := client.ChatWithTools(context.Background(), ToolChatRequest{
			Messages: []ToolMessage{{Role: "user", Content: "halo"}},
			Tools:    finishTool,
		})
		if err == nil || !strings.Contains(err.Error(), "ai provider 429: quota exhausted for gemini-3.1-flash-lite") {
			t.Fatalf("err = %v, want final 429 error", err)
		}
		if len(seenModels) != 2 {
			t.Errorf("requests = %d (%v), want 2", len(seenModels), seenModels)
		}
	})

	t.Run("deduplicates primary and fallback models", func(t *testing.T) {
		var seenModels []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			model, _ := body["model"].(string)
			seenModels = append(seenModels, model)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
		}))
		defer server.Close()

		client := New("test-key", server.URL, "", "gemini-3.5-flash-lite", "", "", 0).
			WithFallbackModels("gemini-3.5-flash-lite", " ", "gemini-3.1-flash-lite", "gemini-3.1-flash-lite")
		_, err := client.ChatWithTools(context.Background(), ToolChatRequest{
			Messages: []ToolMessage{{Role: "user", Content: "halo"}},
			Tools:    finishTool,
		})
		if err == nil {
			t.Fatal("expected error when all unique models return 429")
		}
		if len(seenModels) != 2 || seenModels[0] != "gemini-3.5-flash-lite" || seenModels[1] != "gemini-3.1-flash-lite" {
			t.Errorf("seenModels = %v, want [gemini-3.5-flash-lite gemini-3.1-flash-lite]", seenModels)
		}
	})
}

func TestTranscribeUsesDedicatedSTTAPIKeyAndBaseURL(t *testing.T) {
	var (
		gotAuth     string
		gotModel    string
		gotLang     string
		gotFilename string
	)
	sttServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			t.Errorf("path = %q, want /audio/transcriptions", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gotModel = r.FormValue("model")
		gotLang = r.FormValue("language")
		_, hdr, err := r.FormFile("file")
		if err != nil {
			t.Errorf("form file: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gotFilename = hdr.Filename
		_, _ = w.Write([]byte(`{"text":"  catat kopi 18rb  "}`))
	}))
	defer sttServer.Close()

	client := New("chat-key", "https://chat.example/v1", sttServer.URL, "deepseek-v4.1-flash", "whisper-large-v3-turbo", "fisca-assistant", 0).
		WithSTTAPIKey("gsk-test-stt-key")

	if !client.STTAvailable() {
		t.Fatal("STTAvailable() = false, want true")
	}
	got, err := client.Transcribe(context.Background(), "rekaman.mp4", strings.NewReader("fake-audio-bytes"))
	if err != nil {
		t.Fatalf("Transcribe() error = %v", err)
	}
	if got != "catat kopi 18rb" {
		t.Errorf("transcript = %q, want %q", got, "catat kopi 18rb")
	}
	if gotAuth != "Bearer gsk-test-stt-key" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer gsk-test-stt-key")
	}
	if gotModel != "whisper-large-v3-turbo" {
		t.Errorf("model = %q, want %q", gotModel, "whisper-large-v3-turbo")
	}
	if gotLang != "id" {
		t.Errorf("language = %q, want %q", gotLang, "id")
	}
	if gotFilename != "rekaman.mp4" {
		t.Errorf("filename = %q, want %q", gotFilename, "rekaman.mp4")
	}
}
