package service

import "testing"

func TestSubscriptionInput(t *testing.T) {
	valid := SubscriptionInput{Name: "  AI Pro  ", Amount: 100000, DueDate: "2026-12-31", Cycle: "monthly"}
	input, date, err := subscriptionInput(valid)
	if err != nil || input.Name != "AI Pro" || date.Format("2006-01-02") != valid.DueDate {
		t.Fatalf("valid input: %+v %v %v", input, date, err)
	}
	cases := []SubscriptionInput{
		{Name: " ", Amount: 1, DueDate: valid.DueDate, Cycle: valid.Cycle},
		{Name: valid.Name, Amount: 0, DueDate: valid.DueDate, Cycle: valid.Cycle},
		{Name: valid.Name, Amount: 1, DueDate: "2026-02-30", Cycle: valid.Cycle},
		{Name: valid.Name, Amount: 1, DueDate: valid.DueDate, Cycle: "weekly"},
	}
	for _, input := range cases {
		if _, _, err := subscriptionInput(input); err == nil {
			t.Errorf("expected validation error for %+v", input)
		}
	}
}
