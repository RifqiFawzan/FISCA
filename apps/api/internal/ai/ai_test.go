package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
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
