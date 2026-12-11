package period

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DateRange is an inclusive YYYY-MM-DD date window in the user's timezone.
type DateRange struct {
	From string
	To   string
}

// PeriodKey encodes the DateRange for period.Parse: a single day uses YYYY-MM-DD,
// while multi-day windows use YYYY-MM-DD..YYYY-MM-DD.
func (d DateRange) PeriodKey() string {
	if d.From == d.To {
		return d.From
	}
	return d.From + ".." + d.To
}

// PhraseStatus describes whether a user message carries a concrete date range,
// an ambiguous phrase that needs clarification, or no recognized date phrase.
type PhraseStatus string

const (
	PhraseNone      PhraseStatus = "none"
	PhraseMatched   PhraseStatus = "matched"
	PhraseAmbiguous PhraseStatus = "ambiguous"
)

// DatePhraseResult holds the deterministic resolution of a date phrase.
type DatePhraseResult struct {
	Status PhraseStatus
	Range  DateRange
	Label  string
}

var (
	ambiguousDatePhraseRe = regexp.MustCompile(`\b(?:jumat|senin|selasa|rabu|kamis|sabtu|minggu)\s+depan\b|\bakhir\s+bulan\b`)
	siklusLaluRe          = regexp.MustCompile(`\b(?:siklus|periode\s+gajian)\s+(?:lalu|kemarin|sebelumnya)\b`)
	siklusIniRe           = regexp.MustCompile(`\b(?:siklus|periode\s+gajian)\s+(?:ini|berjalan|sekarang)\b`)
	kemarinLusaRe         = regexp.MustCompile(`\bkemarin\s+lusa\b`)
	bulanKemarinRe        = regexp.MustCompile(`\bbulan\s+kemarin\b`)
	kemarinRe             = regexp.MustCompile(`\bkemarin\b`)
	hariIniRe             = regexp.MustCompile(`\bhari\s+ini\b`)
	lastNDaysRe           = regexp.MustCompile(`\b(\d{1,3})\s+hari\s+terakhir\b`)
	mingguLaluRe          = regexp.MustCompile(`\bminggu\s+lalu\b`)
	mingguIniRe           = regexp.MustCompile(`\bminggu\s+ini\b`)
	bulanLaluRe           = regexp.MustCompile(`\bbulan\s+lalu\b`)
	bulanIniRe            = regexp.MustCompile(`\bbulan\s+ini\b`)
)

// TodayIn returns now's calendar date (YYYY-MM-DD) in loc, defaulting to Asia/Jakarta.
func TodayIn(now time.Time, loc *time.Location) string {
	if loc == nil {
		loc = Location("")
	}
	return now.In(loc).Format("2006-01-02")
}

// ParseDatePhrase deterministically resolves Indonesian relative date phrases
// relative to now in loc. Checked longest/most-specific first so "kemarin lusa"
// and "bulan kemarin" are never misread as "kemarin".
func ParseDatePhrase(text string, now time.Time, loc *time.Location) DatePhraseResult {
	return ParseDatePhraseWithPayday(text, now, loc, 1)
}

// ParseDatePhraseWithPayday resolves Indonesian relative date phrases relative
// to now in loc and the user's payday cycle start day (1..28). When paydayDay > 1,
// "bulan ini"/"siklus ini" and "bulan lalu"/"siklus lalu" map to payday cycles.
func ParseDatePhraseWithPayday(text string, now time.Time, loc *time.Location, paydayDay int) DatePhraseResult {
	if loc == nil {
		loc = Location("")
	}
	paydayDay = NormalizePayday(paydayDay)
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	lower := strings.ToLower(text)

	if ambiguousDatePhraseRe.MatchString(lower) {
		return DatePhraseResult{Status: PhraseAmbiguous}
	}
	if siklusLaluRe.MatchString(lower) {
		r := ShiftCycle(CurrentCycle(loc, now, paydayDay), -1, loc, paydayDay)
		return matchedRange(r, loc, "siklus lalu")
	}
	if siklusIniRe.MatchString(lower) {
		r := CurrentCycle(loc, now, paydayDay)
		return matchedRange(r, loc, "siklus ini")
	}
	if kemarinLusaRe.MatchString(lower) {
		d := today.AddDate(0, 0, -2)
		return matchedSingleDay(d, "kemarin lusa")
	}
	if bulanKemarinRe.MatchString(lower) {
		if paydayDay > 1 {
			r := ShiftCycle(CurrentCycle(loc, now, paydayDay), -1, loc, paydayDay)
			return matchedRange(r, loc, "siklus lalu")
		}
		return matchedPrevMonth(today, loc, "bulan lalu")
	}
	if kemarinRe.MatchString(lower) {
		d := today.AddDate(0, 0, -1)
		return matchedSingleDay(d, "kemarin")
	}
	if hariIniRe.MatchString(lower) {
		return matchedSingleDay(today, "hari ini")
	}
	if m := lastNDaysRe.FindStringSubmatch(lower); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 365 {
			start := today.AddDate(0, 0, -(n - 1))
			return DatePhraseResult{
				Status: PhraseMatched,
				Range:  DateRange{From: start.Format("2006-01-02"), To: today.Format("2006-01-02")},
				Label:  fmt.Sprintf("%d hari terakhir", n),
			}
		}
	}
	if mingguLaluRe.MatchString(lower) {
		thisMon := startOfWeekMonday(today)
		prevMon := thisMon.AddDate(0, 0, -7)
		prevSun := thisMon.AddDate(0, 0, -1)
		return DatePhraseResult{
			Status: PhraseMatched,
			Range:  DateRange{From: prevMon.Format("2006-01-02"), To: prevSun.Format("2006-01-02")},
			Label:  "minggu lalu",
		}
	}
	if mingguIniRe.MatchString(lower) {
		thisMon := startOfWeekMonday(today)
		thisSun := thisMon.AddDate(0, 0, 6)
		return DatePhraseResult{
			Status: PhraseMatched,
			Range:  DateRange{From: thisMon.Format("2006-01-02"), To: thisSun.Format("2006-01-02")},
			Label:  "minggu ini",
		}
	}
	if bulanLaluRe.MatchString(lower) {
		if paydayDay > 1 {
			r := ShiftCycle(CurrentCycle(loc, now, paydayDay), -1, loc, paydayDay)
			return matchedRange(r, loc, "siklus lalu")
		}
		return matchedPrevMonth(today, loc, "bulan lalu")
	}
	if bulanIniRe.MatchString(lower) {
		if paydayDay > 1 {
			r := CurrentCycle(loc, now, paydayDay)
			return matchedRange(r, loc, "siklus ini")
		}
		firstOfThis := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, loc)
		lastOfThis := firstOfThis.AddDate(0, 1, -1)
		return DatePhraseResult{
			Status: PhraseMatched,
			Range:  DateRange{From: firstOfThis.Format("2006-01-02"), To: lastOfThis.Format("2006-01-02")},
			Label:  "bulan ini",
		}
	}
	return DatePhraseResult{Status: PhraseNone}
}

// CheckDateRange verifies model-supplied YYYY-MM-DD bounds against any date
// phrase present in requestText, returning a concrete rejection reason on mismatch.
func CheckDateRange(args DateRange, requestText string, now time.Time, loc *time.Location) (bool, string) {
	return CheckDateRangeWithPayday(args, requestText, now, loc, 1)
}

// CheckDateRangeWithPayday verifies model-supplied YYYY-MM-DD bounds against any
// date phrase in requestText using paydayDay for monthly/cycle phrases.
func CheckDateRangeWithPayday(args DateRange, requestText string, now time.Time, loc *time.Location, paydayDay int) (bool, string) {
	if loc == nil {
		loc = Location("")
	}
	expected := ParseDatePhraseWithPayday(requestText, now, loc, paydayDay)
	if expected.Status == PhraseAmbiguous {
		return false, "Frasa tanggal ambigu. Tanyakan tanggal pastinya ke user."
	}

	from, errFrom := time.ParseInLocation("2006-01-02", args.From, loc)
	to, errTo := time.ParseInLocation("2006-01-02", args.To, loc)
	if errFrom != nil || errTo != nil || len(args.From) != 10 || len(args.To) != 10 {
		return false, "Format tanggal harus YYYY-MM-DD."
	}

	if expected.Status == PhraseMatched && (args.From != expected.Range.From || args.To != expected.Range.To) {
		return false, fmt.Sprintf("Rentang salah. Teks user berarti %s s/d %s. Panggil ulang dengan rentang itu.", expected.Range.From, expected.Range.To)
	}
	if from.After(to) {
		return false, "from lebih besar dari to."
	}
	return true, ""
}

func matchedRange(r Range, loc *time.Location, label string) DatePhraseResult {
	return DatePhraseResult{
		Status: PhraseMatched,
		Range: DateRange{
			From: r.StartDate.In(loc).Format("2006-01-02"),
			To:   r.EndDate.In(loc).AddDate(0, 0, -1).Format("2006-01-02"),
		},
		Label: label,
	}
}

func startOfWeekMonday(today time.Time) time.Time {
	daysSinceMonday := (int(today.Weekday()) + 6) % 7
	return today.AddDate(0, 0, -daysSinceMonday)
}

func matchedSingleDay(d time.Time, label string) DatePhraseResult {
	iso := d.Format("2006-01-02")
	return DatePhraseResult{
		Status: PhraseMatched,
		Range:  DateRange{From: iso, To: iso},
		Label:  label,
	}
}

func matchedPrevMonth(today time.Time, loc *time.Location, label string) DatePhraseResult {
	firstOfThis := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, loc)
	firstOfLast := firstOfThis.AddDate(0, -1, 0)
	lastOfLast := firstOfThis.AddDate(0, 0, -1)
	return DatePhraseResult{
		Status: PhraseMatched,
		Range:  DateRange{From: firstOfLast.Format("2006-01-02"), To: lastOfLast.Format("2006-01-02")},
		Label:  label,
	}
}
