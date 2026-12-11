package period

import (
	"strings"
	"testing"
	"time"
)

func TestParseDatePhraseRegression(t *testing.T) {
	loc := jakarta(t)
	// Fixed reference day matching fisca-ai-chat-arahan.md Section 9: 2026-12-10 15:00 WIB (Thursday).
	now := time.Date(2026, time.December, 10, 15, 0, 0, 0, loc)

	cases := []struct {
		name       string
		text       string
		now        time.Time
		wantStatus PhraseStatus
		wantFrom   string
		wantTo     string
	}{
		{"kemarin", "pengeluaran kemarin berapa?", now, PhraseMatched, "2026-12-09", "2026-12-09"},
		{"kemarin lusa", "catat atau cek pengeluaran kemarin lusa", now, PhraseMatched, "2026-12-08", "2026-12-08"},
		{"7 hari terakhir", "pengeluaran 7 hari terakhir", now, PhraseMatched, "2026-12-04", "2026-12-10"},
		{"bulan lalu", "pengeluaran bulan lalu", now, PhraseMatched, "2026-11-01", "2026-11-30"},
		{
			"bulan lalu across year boundary",
			"pengeluaran bulan lalu",
			time.Date(2026, time.January, 15, 10, 0, 0, 0, loc),
			PhraseMatched, "2025-12-01", "2025-12-31",
		},
		{"jumat depan ambiguous", "pengeluaran jumat depan berapa?", now, PhraseAmbiguous, "", ""},
		{"senin depan ambiguous", "rencana senin depan", now, PhraseAmbiguous, "", ""},
		{"minggu depan ambiguous", "rencana minggu depan", now, PhraseAmbiguous, "", ""},
		{"akhir bulan ambiguous", "tagihan akhir bulan", now, PhraseAmbiguous, "", ""},
		{"no date phrase", "pengeluaran makan", now, PhraseNone, "", ""},
		{
			"00:30 WIB equals 17:30 UTC previous day (hari ini)",
			"pengeluaran hari ini",
			time.Date(2026, time.December, 9, 17, 30, 0, 0, time.UTC),
			PhraseMatched, "2026-12-10", "2026-12-10",
		},
		{
			"00:30 WIB equals 17:30 UTC previous day (kemarin)",
			"pengeluaran kemarin",
			time.Date(2026, time.December, 9, 17, 30, 0, 0, time.UTC),
			PhraseMatched, "2026-12-09", "2026-12-09",
		},
		{"minggu lalu on Thursday", "pengeluaran minggu lalu", now, PhraseMatched, "2026-11-30", "2026-12-06"},
		{
			"minggu lalu on Monday",
			"pengeluaran minggu lalu",
			time.Date(2026, time.December, 7, 9, 0, 0, 0, loc),
			PhraseMatched, "2026-11-30", "2026-12-06",
		},
		{
			"minggu lalu on Sunday",
			"pengeluaran minggu lalu",
			time.Date(2026, time.December, 13, 21, 0, 0, 0, loc),
			PhraseMatched, "2026-11-30", "2026-12-06",
		},
		{"minggu ini on Thursday", "pengeluaran minggu ini", now, PhraseMatched, "2026-12-07", "2026-12-13"},
		{"bulan ini", "pengeluaran bulan ini", now, PhraseMatched, "2026-12-01", "2026-12-31"},
		{"bulan kemarin not mistaken for kemarin", "pengeluaran bulan kemarin", now, PhraseMatched, "2026-11-01", "2026-11-30"},
		{
			"bulan lalu non-leap february",
			"pengeluaran bulan lalu",
			time.Date(2026, time.March, 31, 12, 0, 0, 0, loc),
			PhraseMatched, "2026-02-01", "2026-02-28",
		},
		{
			"bulan lalu leap february",
			"pengeluaran bulan lalu",
			time.Date(2024, time.March, 31, 12, 0, 0, 0, loc),
			PhraseMatched, "2024-02-01", "2024-02-29",
		},
		{"0 hari terakhir rejected", "pengeluaran 0 hari terakhir", now, PhraseNone, "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseDatePhrase(tc.text, tc.now, loc)
			if got.Status != tc.wantStatus {
				t.Fatalf("ParseDatePhrase(%q) status = %q, want %q", tc.text, got.Status, tc.wantStatus)
			}
			if got.Range.From != tc.wantFrom || got.Range.To != tc.wantTo {
				t.Fatalf("ParseDatePhrase(%q) range = (%q, %q), want (%q, %q)",
					tc.text, got.Range.From, got.Range.To, tc.wantFrom, tc.wantTo)
			}
		})
	}
}

func TestTodayInWIBAtEarlyMorning(t *testing.T) {
	loc := jakarta(t)
	utcPrevDay := time.Date(2026, time.December, 9, 17, 30, 0, 0, time.UTC)
	if got := TodayIn(utcPrevDay, loc); got != "2026-12-10" {
		t.Fatalf("TodayIn(2026-12-09 17:30 UTC, WIB) = %q, want 2026-12-10", got)
	}
}

func TestCheckDateRange(t *testing.T) {
	loc := jakarta(t)
	now := time.Date(2026, time.December, 10, 15, 0, 0, 0, loc)

	ok, reason := CheckDateRange(DateRange{From: "2026-12-04", To: "2026-12-10"}, "pengeluaran kemarin", now, loc)
	if ok || !strings.Contains(reason, "2026-12-09 s/d 2026-12-09") {
		t.Errorf("wrong 7d range on kemarin = (%v, %q), want rejection pointing to 2026-12-09", ok, reason)
	}

	ok, reason = CheckDateRange(DateRange{From: "2026-12-09", To: "2026-12-09"}, "pengeluaran kemarin", now, loc)
	if !ok || reason != "" {
		t.Errorf("exact yesterday range = (%v, %q), want (true, \"\")", ok, reason)
	}

	ok, reason = CheckDateRange(DateRange{From: "2026-12-11", To: "2026-12-11"}, "pengeluaran jumat depan", now, loc)
	if ok || !strings.Contains(strings.ToLower(reason), "ambigu") {
		t.Errorf("ambiguous phrase = (%v, %q), want ambiguous rejection", ok, reason)
	}

	ok, reason = CheckDateRange(DateRange{From: "2026-12-10", To: "2026-12-05"}, "pengeluaran makan", now, loc)
	if ok || !strings.Contains(reason, "from lebih besar dari to") {
		t.Errorf("inverted range = (%v, %q), want from > to rejection", ok, reason)
	}
}

func TestParseDatePhraseWithPayday(t *testing.T) {
	loc := jakarta(t)
	now := time.Date(2026, time.December, 10, 15, 0, 0, 0, loc)

	cases := []struct {
		name      string
		text      string
		paydayDay int
		wantFrom  string
		wantTo    string
		wantLabel string
	}{
		{"siklus ini payday 16", "pengeluaran siklus ini", 16, "2026-11-16", "2026-12-15", "siklus ini"},
		{"bulan ini payday 16", "pengeluaran bulan ini", 16, "2026-11-16", "2026-12-15", "siklus ini"},
		{"periode gajian berjalan payday 16", "cek periode gajian ini", 16, "2026-11-16", "2026-12-15", "siklus ini"},
		{"siklus lalu payday 16", "pengeluaran siklus lalu", 16, "2026-10-16", "2026-11-15", "siklus lalu"},
		{"bulan lalu payday 16", "pengeluaran bulan lalu", 16, "2026-10-16", "2026-11-15", "siklus lalu"},
		{"kemarin unaffected by payday", "pengeluaran kemarin", 16, "2026-12-09", "2026-12-09", "kemarin"},
		{"bulan ini payday 1 keeps calendar", "pengeluaran bulan ini", 1, "2026-12-01", "2026-12-31", "bulan ini"},
		{"bulan lalu payday 1 keeps calendar", "pengeluaran bulan lalu", 1, "2026-11-01", "2026-11-30", "bulan lalu"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseDatePhraseWithPayday(tc.text, now, loc, tc.paydayDay)
			if got.Status != PhraseMatched {
				t.Fatalf("status = %q, want matched", got.Status)
			}
			if got.Range.From != tc.wantFrom || got.Range.To != tc.wantTo || got.Label != tc.wantLabel {
				t.Fatalf("got (%s..%s, %q), want (%s..%s, %q)",
					got.Range.From, got.Range.To, got.Label, tc.wantFrom, tc.wantTo, tc.wantLabel)
			}
		})
	}
}

func TestCheckDateRangeWithPayday(t *testing.T) {
	loc := jakarta(t)
	now := time.Date(2026, time.December, 10, 15, 0, 0, 0, loc)

	ok, reason := CheckDateRangeWithPayday(DateRange{From: "2026-12-01", To: "2026-12-31"}, "pengeluaran siklus ini", now, loc, 16)
	if ok || !strings.Contains(reason, "2026-11-16 s/d 2026-12-15") {
		t.Errorf("calendar range with payday 16 = (%v, %q), want rejection pointing to 2026-11-16 s/d 2026-12-15", ok, reason)
	}

	ok, reason = CheckDateRangeWithPayday(DateRange{From: "2026-11-16", To: "2026-12-15"}, "pengeluaran bulan ini", now, loc, 16)
	if !ok || reason != "" {
		t.Errorf("exact payday cycle range = (%v, %q), want (true, \"\")", ok, reason)
	}
}
