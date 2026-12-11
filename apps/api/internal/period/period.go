// Package period resolves reporting periods in the user's timezone.
//
// Every range returned is half-open: [Start, End). Start/End are UTC instants;
// StartDate/EndDate are the calendar dates in the user's location, which is what
// budgets store (plan.md §5.3).
package period

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Range is a resolved reporting period.
type Range struct {
	Start     time.Time
	End       time.Time
	StartDate time.Time // midnight in Loc
	EndDate   time.Time // midnight in Loc, exclusive
	Key       string    // e.g. "2026-11"
	Label     string    // e.g. "November 2026"
	Bucket    string    // day | week | month
}

// Location loads a timezone, falling back to Asia/Jakarta when invalid.
func Location(name string) *time.Location {
	if name == "" {
		name = "Asia/Jakarta"
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.FixedZone("WIB", 7*60*60)
	}
	return loc
}

// CurrentMonth returns the month containing now in loc.
func CurrentMonth(loc *time.Location, now time.Time) Range {
	local := now.In(loc)
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	return monthRange(start, loc)
}

// NormalizePayday clamps a payday day of month to 1..28, defaulting invalid values to 1.
func NormalizePayday(day int) int {
	if day < 1 || day > 28 {
		return 1
	}
	return day
}

// CurrentCycle returns the billing/payday cycle containing now in loc.
// When paydayDay is 1 (default), it matches the calendar month.
func CurrentCycle(loc *time.Location, now time.Time, paydayDay int) Range {
	if loc == nil {
		loc = Location("")
	}
	paydayDay = NormalizePayday(paydayDay)
	if paydayDay == 1 {
		return CurrentMonth(loc, now)
	}
	local := now.In(loc)
	var start time.Time
	if local.Day() >= paydayDay {
		start = time.Date(local.Year(), local.Month(), paydayDay, 0, 0, 0, 0, loc)
	} else {
		prevMonth := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, -1, 0)
		start = time.Date(prevMonth.Year(), prevMonth.Month(), paydayDay, 0, 0, 0, 0, loc)
	}
	return cycleRange(start, paydayDay, loc)
}

// CycleOf returns the payday cycle containing t in loc.
func CycleOf(t time.Time, loc *time.Location, paydayDay int) Range {
	return CurrentCycle(loc, t, paydayDay)
}

// ShiftCycle moves a monthly or payday cycle range by n months.
func ShiftCycle(r Range, n int, loc *time.Location, paydayDay int) Range {
	if loc == nil {
		loc = Location("")
	}
	paydayDay = NormalizePayday(paydayDay)
	if paydayDay == 1 {
		return Shift(r, n, loc)
	}
	base := r.StartDate.In(loc)
	targetMonth := time.Date(base.Year(), base.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, n, 0)
	start := time.Date(targetMonth.Year(), targetMonth.Month(), paydayDay, 0, 0, 0, 0, loc)
	return cycleRange(start, paydayDay, loc)
}

// ParseWithPayday resolves a period query relative to a custom monthly payday cycle
// when paydayDay > 1, falling back to Parse otherwise or for explicit ranges.
func ParseWithPayday(raw string, loc *time.Location, now time.Time, paydayDay int) (Range, error) {
	if loc == nil {
		loc = Location("")
	}
	paydayDay = NormalizePayday(paydayDay)
	if paydayDay == 1 {
		return Parse(raw, loc, now)
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "this_month", "bulan_ini", "current_month", "this_cycle", "siklus_ini":
		return CurrentCycle(loc, now, paydayDay), nil
	case "last_month", "bulan_lalu", "last_cycle", "siklus_lalu":
		return ShiftCycle(CurrentCycle(loc, now, paydayDay), -1, loc, paydayDay), nil
	case "next_month", "bulan_depan", "next_cycle", "siklus_depan":
		return ShiftCycle(CurrentCycle(loc, now, paydayDay), 1, loc, paydayDay), nil
	}
	return Parse(raw, loc, now)
}

func cycleRange(start time.Time, paydayDay int, loc *time.Location) Range {
	nextMonth := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, 1, 0)
	end := time.Date(nextMonth.Year(), nextMonth.Month(), paydayDay, 0, 0, 0, 0, loc)
	r := fullRange(start, end, loc, dayWindowLabel(start, end), "month")
	r.Key = start.In(loc).Format("2006-01-02") + ".." + end.In(loc).AddDate(0, 0, -1).Format("2006-01-02")
	return r
}

// Parse resolves a period query. Supported values:
//
//	"" | "this_month" | "bulan_ini" | "current_month"
//	"last_month" | "bulan_lalu"
//	"next_month" | "bulan_depan"
//	"Nd" (rolling N days, e.g. "2d" for "2 hari terakhir"; "7d"/"30d"/"90d")
//	"1y"
//	"Nm" (rolling N months, e.g. "3m" for "3 bulan terakhir")
//	"YYYY-MM"
//	"YYYY-MM-DD" (single day)
//	"YYYY-MM-DD..YYYY-MM-DD" (inclusive day range)
func Parse(raw string, loc *time.Location, now time.Time) (Range, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	local := now.In(loc)

	// "hari ini" (prompt AI, pencarian, UI) = satu hari kalender hari ini;
	// dipetakan ke jalur single-day yang sudah ada.
	if raw == "today" || raw == "hari_ini" || raw == "hari ini" || raw == "hari-ini" {
		raw = local.Format("2006-01-02")
	}

	switch raw {
	case "", "this_month", "bulan_ini", "current_month":
		return CurrentMonth(loc, now), nil
	case "last_month", "bulan_lalu":
		return Shift(CurrentMonth(loc, now), -1, loc), nil
	case "next_month", "bulan_depan":
		return Shift(CurrentMonth(loc, now), 1, loc), nil
	case "this_year", "tahun_ini":
		start := time.Date(local.Year(), time.January, 1, 0, 0, 0, 0, loc)
		end := start.AddDate(1, 0, 0)
		return fullRange(start, end, loc, "Tahun "+fmt.Sprint(local.Year()), "tahun"), nil
	case "last_year", "tahun_lalu":
		start := time.Date(local.Year()-1, time.January, 1, 0, 0, 0, 0, loc)
		end := start.AddDate(1, 0, 0)
		return fullRange(start, end, loc, "Tahun "+fmt.Sprint(local.Year()-1), "tahun"), nil
	case "1y":
		start := local.AddDate(-1, 0, 0)
		return fullRange(start, local, loc, "12 bulan terakhir", "month"), nil
	}

	// Rolling days: "2d" = the last two days including today. Any N works so
	// "pengeluaran 2 hari" gets its own window instead of falling back to 7d;
	// "7d"/"30d"/"90d" keep their historical meaning through this path.
	if strings.HasSuffix(raw, "d") {
		if days, err := strconv.Atoi(strings.TrimSuffix(raw, "d")); err == nil && days >= 1 && days <= 365 {
			return dayRange(local.AddDate(0, 0, -(days - 1)), local, loc), nil
		}
	}

	// Rolling months: "3m" = the last three months including today. The window
	// ends tomorrow so today stays inside the range (half-open [start, end)).
	if strings.HasSuffix(raw, "m") {
		months, err := strconv.Atoi(strings.TrimSuffix(raw, "m"))
		if err == nil && months >= 1 && months <= 60 {
			today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
			start := today.AddDate(0, -months, 0)
			end := today.AddDate(0, 0, 1)
			bucket := "day"
			if months >= 3 {
				bucket = "month"
			}
			return fullRange(start, end, loc, fmt.Sprintf("%d bulan terakhir", months), bucket), nil
		}
	}

	if strings.Contains(raw, "..") {
		parts := strings.Split(raw, "..")
		if len(parts) != 2 || len(parts[0]) != 10 || len(parts[1]) != 10 {
			return Range{}, fmt.Errorf("period tidak valid: %q", raw)
		}
		from, errFrom := time.ParseInLocation("2006-01-02", parts[0], loc)
		to, errTo := time.ParseInLocation("2006-01-02", parts[1], loc)
		if errFrom != nil || errTo != nil || from.After(to) {
			return Range{}, fmt.Errorf("period tidak valid: %q", raw)
		}
		if from.Equal(to) {
			return fullRange(from, from.AddDate(0, 0, 1), loc,
				fmt.Sprintf("%d %s %d", from.Day(), monthName(from.Month()), from.Year()), "day"), nil
		}
		if from.Day() == 1 && from.AddDate(0, 1, 0).Equal(to.AddDate(0, 0, 1)) {
			return monthRange(from, loc), nil
		}
		return dayRange(from, to, loc), nil
	}
	if len(raw) == 7 {
		t, err := time.ParseInLocation("2006-01", raw, loc)
		if err != nil {
			return Range{}, fmt.Errorf("period tidak valid: %q", raw)
		}
		return monthRange(t, loc), nil
	}
	if len(raw) == 10 {
		t, err := time.ParseInLocation("2006-01-02", raw, loc)
		if err != nil {
			return Range{}, fmt.Errorf("period tidak valid: %q", raw)
		}
		end := t.AddDate(0, 0, 1)
		return fullRange(t, end, loc,
			fmt.Sprintf("%d %s %d", t.Day(), monthName(t.Month()), t.Year()), "day"), nil
	}
	return Range{}, fmt.Errorf("period tidak valid: %q", raw)
}

// Shift moves a monthly range by n months.
func Shift(r Range, n int, loc *time.Location) Range {
	start := r.StartDate.In(loc).AddDate(0, n, 0)
	start = time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, loc)
	return monthRange(start, loc)
}

// MonthOf returns the monthly range containing t.
func MonthOf(t time.Time, loc *time.Location) Range {
	local := t.In(loc)
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	return monthRange(start, loc)
}

func monthRange(start time.Time, loc *time.Location) Range {
	end := time.Date(start.Year(), start.Month()+1, 1, 0, 0, 0, 0, loc)
	return fullRange(start, end, loc,
		fmt.Sprintf("%s %d", monthName(start.Month()), start.Year()), "month")
}

func dayRange(start, endLocal time.Time, loc *time.Location) Range {
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	end := time.Date(endLocal.Year(), endLocal.Month(), endLocal.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
	return fullRange(start, end, loc, dayWindowLabel(start, end), "day")
}

// dayWindowLabel names a rolling day window by its dates ("17-23 November
// 2026"). It must not say "Periode terpilih": the reply template already
// prefixes "Periode", and the reader needs the actual range.
func dayWindowLabel(start, endExclusive time.Time) string {
	end := endExclusive.AddDate(0, 0, -1)
	if start.Year() == end.Year() && start.Month() == end.Month() {
		return fmt.Sprintf("%d-%d %s %d", start.Day(), end.Day(), monthName(start.Month()), start.Year())
	}
	if start.Year() != end.Year() {
		return fmt.Sprintf("%d %s %d - %d %s %d",
			start.Day(), monthName(start.Month()), start.Year(),
			end.Day(), monthName(end.Month()), end.Year())
	}
	return fmt.Sprintf("%d %s - %d %s %d",
		start.Day(), monthName(start.Month()),
		end.Day(), monthName(end.Month()), end.Year())
}

func fullRange(start, end time.Time, loc *time.Location, label, bucket string) Range {
	return Range{
		Start:     start.UTC(),
		End:       end.UTC(),
		StartDate: start.In(loc),
		EndDate:   end.In(loc),
		Key:       start.In(loc).Format("2006-01"),
		Label:     label,
		Bucket:    bucket,
	}
}

// Date converts a range boundary to the pgtype.Date value used by budgets.
func Date(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func monthName(m time.Month) string {
	names := [...]string{
		"Januari", "Februari", "Maret", "April", "Mei", "Juni",
		"Juli", "Agustus", "September", "Oktober", "November", "Desember",
	}
	if m < time.January || m > time.December {
		return ""
	}
	return names[m-1]
}
