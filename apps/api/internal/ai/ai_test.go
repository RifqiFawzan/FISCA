package ai

import "testing"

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
