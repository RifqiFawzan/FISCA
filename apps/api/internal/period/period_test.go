package period

import (
	"testing"
	"time"
)

func jakarta(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	return loc
}

// now is 2026-11-08 10:00 WIB. Ranges must be computed in the user's zone, not
// in UTC, otherwise the first seven hours of every month land in the wrong one.
func fixedNow(t *testing.T) time.Time {
	t.Helper()
	return time.Date(2026, time.November, 8, 10, 0, 0, 0, jakarta(t))
}

func TestParseThisMonth(t *testing.T) {
	loc := jakarta(t)
	got, err := Parse("this_month", loc, fixedNow(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantStart := time.Date(2026, time.November, 1, 0, 0, 0, 0, loc)
	wantEnd := time.Date(2026, time.December, 1, 0, 0, 0, 0, loc)
	if !got.Start.Equal(wantStart) || !got.End.Equal(wantEnd) {
		t.Fatalf("range = [%s, %s), want [%s, %s)", got.Start, got.End, wantStart, wantEnd)
	}
	if got.Key != "2026-11" {
		t.Errorf("key = %q, want 2026-11", got.Key)
	}
	if got.Label != "November 2026" {
		t.Errorf("label = %q, want November 2026", got.Label)
	}
}

func TestParseLastMonth(t *testing.T) {
	loc := jakarta(t)
	got, err := Parse("last_month", loc, fixedNow(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantStart := time.Date(2026, time.October, 1, 0, 0, 0, 0, loc)
	wantEnd := time.Date(2026, time.November, 1, 0, 0, 0, 0, loc)
	if !got.Start.Equal(wantStart) || !got.End.Equal(wantEnd) {
		t.Fatalf("range = [%s, %s), want [%s, %s)", got.Start, got.End, wantStart, wantEnd)
	}
}

func TestParseNextMonth(t *testing.T) {
	loc := jakarta(t)
	got, err := Parse("next_month", loc, fixedNow(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantStart := time.Date(2026, time.December, 1, 0, 0, 0, 0, loc)
	wantEnd := time.Date(2027, time.January, 1, 0, 0, 0, 0, loc)
	if !got.Start.Equal(wantStart) || !got.End.Equal(wantEnd) {
		t.Fatalf("range = [%s, %s), want [%s, %s)", got.Start, got.End, wantStart, wantEnd)
	}
	if got.Key != "2026-12" || got.Label != "Desember 2026" {
		t.Errorf("got (%q, %q), want (2026-12, Desember 2026)", got.Key, got.Label)
	}
}

func TestParseRollingWindows(t *testing.T) {
	loc := jakarta(t)
	now := fixedNow(t)

	cases := []struct {
		raw      string
		wantDays int
	}{
		{"7d", 7},
		{"30d", 30},
		{"90d", 90},
		{"2d", 2},
		{"today", 1},
		{"hari_ini", 1},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := Parse(tc.raw, loc, now)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			days := int(got.End.Sub(got.Start).Hours() / 24)
			if days != tc.wantDays {
				t.Errorf("window = %d days, want %d", days, tc.wantDays)
			}
			if !got.Start.Before(now) || !got.End.After(now) {
				t.Errorf("window [%s, %s) must contain now %s", got.Start, got.End, now)
			}
		})
	}
}

func TestParseExplicitMonthAndDay(t *testing.T) {
	loc := jakarta(t)

	month, err := Parse("2026-02", loc, fixedNow(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if month.Key != "2026-02" {
		t.Errorf("key = %q, want 2026-02", month.Key)
	}
	if days := int(month.End.Sub(month.Start).Hours() / 24); days != 28 {
		t.Errorf("February 2026 window = %d days, want 28", days)
	}

	day, err := Parse("2026-11-08", loc, fixedNow(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if days := int(day.End.Sub(day.Start).Hours() / 24); days != 1 {
		t.Errorf("single-day window = %d days, want 1", days)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	loc := jakarta(t)
	for _, raw := range []string{"kemarin", "2026-13", "2026-11-31", "abc"} {
		if _, err := Parse(raw, loc, fixedNow(t)); err == nil {
			t.Errorf("Parse(%q) = nil error, want rejection", raw)
		}
	}
}

// End is exclusive everywhere: a transaction exactly at midnight on the first
// of next month belongs to the next period, never to this one.
func TestRangeIsHalfOpen(t *testing.T) {
	loc := jakarta(t)
	got, err := Parse("this_month", loc, fixedNow(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	atEnd := got.End
	if !atEnd.Equal(time.Date(2026, time.December, 1, 0, 0, 0, 0, loc)) {
		t.Fatalf("end = %s, want 2026-12-01T00:00:00+07:00", atEnd)
	}
}

// "3 bulan terakhir" and friends resolve to a rolling window that includes
// today (ISSUE-14).
func TestParseRollingMonths(t *testing.T) {
	loc := jakarta(t)
	now := fixedNow(t) // 8 Nov 2026, 10:00 WIB

	got, err := Parse("3m", loc, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantStart := time.Date(2026, time.August, 8, 0, 0, 0, 0, loc)
	wantEnd := time.Date(2026, time.November, 9, 0, 0, 0, 0, loc)
	if !got.Start.In(loc).Equal(wantStart) {
		t.Errorf("start = %s, want %s", got.Start.In(loc), wantStart)
	}
	if !got.End.In(loc).Equal(wantEnd) {
		t.Errorf("end = %s, want %s", got.End.In(loc), wantEnd)
	}
	if got.Label != "3 bulan terakhir" {
		t.Errorf("label = %q, want %q", got.Label, "3 bulan terakhir")
	}
	if got.Bucket != "month" {
		t.Errorf("bucket = %q, want month", got.Bucket)
	}
	// The window must contain now: it is half-open [start, end).
	if now.Before(got.Start) || !now.Before(got.End) {
		t.Errorf("now %s outside [%s, %s)", now, got.Start, got.End)
	}

	// Short windows bucket by day, long ones by month.
	day, err := Parse("1m", loc, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if day.Bucket != "day" {
		t.Errorf("1m bucket = %q, want day", day.Bucket)
	}

	for _, raw := range []string{"0m", "99m", "m", "abc"} {
		if _, err := Parse(raw, loc, now); err == nil {
			t.Errorf("Parse(%q) = nil error, want rejection", raw)
		}
	}
}

func TestParseInclusiveDateRanges(t *testing.T) {
	loc := jakarta(t)
	now := fixedNow(t)

	sevenDays, err := Parse("2026-12-04..2026-12-10", loc, now)
	if err != nil {
		t.Fatalf("Parse 7-day range: %v", err)
	}
	if days := int(sevenDays.End.Sub(sevenDays.Start).Hours() / 24); days != 7 {
		t.Errorf("7-day range span = %d days, want 7", days)
	}

	crossMonth, err := Parse("2026-11-30..2026-12-06", loc, now)
	if err != nil {
		t.Fatalf("Parse cross-month range: %v", err)
	}
	if days := int(crossMonth.End.Sub(crossMonth.Start).Hours() / 24); days != 7 {
		t.Errorf("cross-month span = %d days, want 7", days)
	}
	if crossMonth.Label != "30 November - 6 Desember 2026" {
		t.Errorf("cross-month label = %q", crossMonth.Label)
	}

	crossYear, err := Parse("2025-12-29..2026-01-04", loc, now)
	if err != nil {
		t.Fatalf("Parse cross-year range: %v", err)
	}
	if crossYear.Label != "29 Desember 2025 - 4 Januari 2026" {
		t.Errorf("cross-year label = %q, want %q", crossYear.Label, "29 Desember 2025 - 4 Januari 2026")
	}

	fullMonth, err := Parse("2026-11-01..2026-11-30", loc, now)
	if err != nil {
		t.Fatalf("Parse full-month range: %v", err)
	}
	if fullMonth.Key != "2026-11" || fullMonth.Bucket != "month" || fullMonth.Label != "November 2026" {
		t.Errorf("full-month = (%q, %q, %q), want (2026-11, month, November 2026)",
			fullMonth.Key, fullMonth.Bucket, fullMonth.Label)
	}

	singleDay, err := Parse("2026-12-09..2026-12-09", loc, now)
	if err != nil {
		t.Fatalf("Parse equal-bounds range: %v", err)
	}
	if days := int(singleDay.End.Sub(singleDay.Start).Hours() / 24); days != 1 || singleDay.Bucket != "day" {
		t.Errorf("single-day = (%d days, %q), want (1, day)", days, singleDay.Bucket)
	}

	for _, bad := range []string{"2026-12-10..2026-12-09", "2026-12-01..bad", "2026-12-01..2026-12-05..2026-12-09"} {
		if _, err := Parse(bad, loc, now); err == nil {
			t.Errorf("Parse(%q) = nil error, want rejection", bad)
		}
	}
}

func TestNormalizePayday(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{0, 1},
		{-5, 1},
		{1, 1},
		{16, 16},
		{28, 28},
		{29, 1},
		{31, 1},
	}
	for _, tc := range cases {
		if got := NormalizePayday(tc.in); got != tc.want {
			t.Errorf("NormalizePayday(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestPaydayCycleRanges(t *testing.T) {
	loc := jakarta(t)

	t.Run("default_payday_1_matches_calendar_month", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 14, 0, 0, 0, loc)
		got, err := ParseWithPayday("this_month", loc, now, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Key != "2026-12" || got.Label != "Desember 2026" {
			t.Errorf("got (%q, %q), want (2026-12, Desember 2026)", got.Key, got.Label)
		}
	})

	t.Run("before_payday_16_spans_prev_16_to_curr_15", func(t *testing.T) {
		now := time.Date(2026, time.December, 11, 14, 0, 0, 0, loc)
		got, err := ParseWithPayday("this_month", loc, now, 16)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantStart := time.Date(2026, time.November, 16, 0, 0, 0, 0, loc)
		wantEnd := time.Date(2026, time.December, 16, 0, 0, 0, 0, loc)
		if !got.Start.In(loc).Equal(wantStart) || !got.End.In(loc).Equal(wantEnd) {
			t.Fatalf("range = [%s, %s), want [%s, %s)", got.Start.In(loc), got.End.In(loc), wantStart, wantEnd)
		}
		if got.Key != "2026-11-16..2026-12-15" {
			t.Errorf("key = %q, want 2026-11-16..2026-12-15", got.Key)
		}
		if got.Label != "16 November - 15 Desember 2026" {
			t.Errorf("label = %q, want 16 November - 15 Desember 2026", got.Label)
		}
		if now.Before(got.Start) || !now.Before(got.End) {
			t.Errorf("now %s outside [%s, %s)", now, got.Start, got.End)
		}

		last, err := ParseWithPayday("last_month", loc, now, 16)
		if err != nil {
			t.Fatalf("last_month error: %v", err)
		}
		if last.Key != "2026-10-16..2026-11-15" {
			t.Errorf("last_month key = %q, want 2026-10-16..2026-11-15", last.Key)
		}

		next, err := ParseWithPayday("next_month", loc, now, 16)
		if err != nil {
			t.Fatalf("next_month error: %v", err)
		}
		if next.Key != "2026-12-16..2027-01-15" {
			t.Errorf("next_month key = %q, want 2026-12-16..2027-01-15", next.Key)
		}
	})

	t.Run("on_payday_16_starts_new_cycle", func(t *testing.T) {
		now := time.Date(2026, time.December, 16, 0, 5, 0, 0, loc)
		got := CurrentCycle(loc, now, 16)
		if got.Key != "2026-12-16..2027-01-15" {
			t.Errorf("key = %q, want 2026-12-16..2027-01-15", got.Key)
		}
	})

	t.Run("february_and_year_crossovers", func(t *testing.T) {
		febNow := time.Date(2026, time.March, 10, 9, 0, 0, 0, loc)
		febCycle := CycleOf(febNow, loc, 16)
		if febCycle.Key != "2026-02-16..2026-03-15" {
			t.Errorf("feb crossover key = %q, want 2026-02-16..2026-03-15", febCycle.Key)
		}
		if days := int(febCycle.End.Sub(febCycle.Start).Hours() / 24); days != 28 {
			t.Errorf("feb cycle span = %d days, want 28", days)
		}

		janNow := time.Date(2027, time.January, 10, 9, 0, 0, 0, loc)
		janCycle := CurrentCycle(loc, janNow, 16)
		if janCycle.Key != "2026-12-16..2027-01-15" {
			t.Errorf("year crossover key = %q, want 2026-12-16..2027-01-15", janCycle.Key)
		}
		if janCycle.Label != "16 Desember 2026 - 15 Januari 2027" {
			t.Errorf("year crossover label = %q", janCycle.Label)
		}

		explicit, err := ParseWithPayday("2026-11", loc, janNow, 16)
		if err != nil {
			t.Fatalf("explicit YYYY-MM error: %v", err)
		}
		if explicit.Key != "2026-11" || explicit.Label != "November 2026" {
			t.Errorf("explicit 2026-11 = (%q, %q), want calendar month", explicit.Key, explicit.Label)
		}
	})
}
