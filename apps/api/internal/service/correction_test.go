package service

import (
	"strings"
	"testing"
)

func TestDetectCorrection(t *testing.T) {
	amount := func(v int64) *int64 { return &v }

	cases := []struct {
		name       string
		text       string
		wantMatch  bool
		wantTarget string
		wantAmount *int64
		wantDesc   string
	}{
		{
			name: "ubah nominal", text: "ubah kopi jadi 15rb",
			wantMatch: true, wantTarget: "kopi", wantAmount: amount(15000),
		},
		{
			name: "ubah deskripsi", text: "ganti kopi jadi teh",
			wantMatch: true, wantTarget: "kopi", wantDesc: "Teh",
		},
		{
			name: "ubah nominal dan deskripsi", text: "edit teh ke 12rb",
			wantMatch: true, wantTarget: "teh", wantAmount: amount(12000),
		},
		{
			name: "koreksi dengan tanggal", text: "koreksi beli makan kemarin jadi 30rb",
			wantMatch: true, wantTarget: "beli makan", wantAmount: amount(30000),
		},
		{
			name: "seharusnya tanpa target", text: "salah, seharusnya 15rb",
			wantMatch: true, wantTarget: "", wantAmount: amount(15000),
		},
		// Sentence types that must keep their own handlers.
		{name: "budget", text: "ubah budget jadi 2jt"},
		{name: "kategori", text: "ganti kategori jadi makanan"},
		{name: "akun", text: "ubah akun jadi BCA"},
		{name: "pertanyaan", text: "berapa pengeluaran bulan ini"},
		{name: "pencatatan baru", text: "catat kopi 18rb"},
		{name: "bukan koreksi", text: "lihat riwayat"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := detectCorrection(tc.text)
			if got.match != tc.wantMatch {
				t.Fatalf("match = %v, want %v", got.match, tc.wantMatch)
			}
			if !tc.wantMatch {
				return
			}
			if got.target != tc.wantTarget {
				t.Errorf("target = %q, want %q", got.target, tc.wantTarget)
			}
			switch {
			case tc.wantAmount == nil && got.amount != nil:
				t.Errorf("amount = %d, want none", *got.amount)
			case tc.wantAmount != nil && got.amount == nil:
				t.Errorf("amount = none, want %d", *tc.wantAmount)
			case tc.wantAmount != nil && *got.amount != *tc.wantAmount:
				t.Errorf("amount = %d, want %d", *got.amount, *tc.wantAmount)
			}
			if got.description != tc.wantDesc {
				t.Errorf("description = %q, want %q", got.description, tc.wantDesc)
			}
		})
	}
}

func TestParseCorrectionValue(t *testing.T) {
	amount, desc := parseCorrectionValue("teh 15rb")
	if amount == nil || *amount != 15000 {
		t.Errorf("amount = %v, want 15000", amount)
	}
	if desc != "Teh" {
		t.Errorf("desc = %q, want %q", desc, "Teh")
	}

	amount, desc = parseCorrectionValue("1,5 jt")
	if amount == nil || *amount != 1500000 {
		t.Errorf("amount = %v, want 1500000", amount)
	}
	if desc != "" {
		t.Errorf("desc = %q, want empty", desc)
	}
}

func TestFindCorrectionTarget(t *testing.T) {
	items := []TransactionDTO{
		{ID: "newest", Description: "Kopi susu"},
		{ID: "older", Description: "Beli makan siang"},
	}

	if got := findCorrectionTarget(items, ""); got == nil || got.ID != "newest" {
		t.Errorf("empty target picked %v, want newest", got)
	}
	if got := findCorrectionTarget(items, "makan"); got == nil || got.ID != "older" {
		t.Errorf("fragment target picked %v, want older", got)
	}
	if got := findCorrectionTarget(items, "sepatu"); got != nil {
		t.Errorf("unmatched fragment picked %v, want nil", got)
	}
	if got := findCorrectionTarget(nil, ""); got != nil {
		t.Errorf("no items picked %v, want nil", got)
	}
}

func TestDetectCorrectionCompoundAndMenjadi(t *testing.T) {
	cases := []struct {
		input            string
		wantTarget       string
		wantAmount       int64
		wantTargetAmount int64
	}{
		{
			input:            "hapus pembelian jam tangan fossil 8 jt ganti jadi 6 juta",
			wantTarget:       "jam tangan fossil",
			wantAmount:       6_000_000,
			wantTargetAmount: 8_000_000,
		},
		{
			input:            "hapus transaksi fossil 8 jt dan rubah menjadi 6 juta",
			wantTarget:       "fossil",
			wantAmount:       6_000_000,
			wantTargetAmount: 8_000_000,
		},
		{
			input:      "ubah kopi menjadi 15rb",
			wantTarget: "kopi",
			wantAmount: 15_000,
		},
	}

	for _, tc := range cases {
		got := detectCorrection(tc.input)
		if got.amount == nil || *got.amount != tc.wantAmount {
			t.Errorf("detectCorrection(%q) amount = %v, want %d", tc.input, got.amount, tc.wantAmount)
		}
		if got.target != tc.wantTarget {
			t.Errorf("detectCorrection(%q) target = %q, want %q", tc.input, got.target, tc.wantTarget)
		}
		if tc.wantTargetAmount > 0 {
			if got.targetAmount == nil || *got.targetAmount != tc.wantTargetAmount {
				t.Errorf("detectCorrection(%q) targetAmount = %v, want %d", tc.input, got.targetAmount, tc.wantTargetAmount)
			}
		} else if got.targetAmount != nil {
			t.Errorf("detectCorrection(%q) targetAmount = %v, want nil", tc.input, *got.targetAmount)
		}
	}
}

func TestFindCorrectionTargetMatching(t *testing.T) {
	items := []TransactionDTO{
		{ID: "nasgor", Description: "Makan nasgor", Amount: 15_000},
		{ID: "dior", Description: "Beli tas dior bulan ini rupiah", Amount: 15_000_000},
		{ID: "fossil-8m", Description: "Jam tangan fossil", Amount: 8_000_000},
		{ID: "fossil-old", Description: "Jam tangan fossil", Amount: 2_500_000},
	}

	wantAmt := int64(8_000_000)
	if got := findCorrectionTargetMatching(items, "fossil", &wantAmt); got == nil || got.ID != "fossil-8m" {
		t.Errorf("targetAmount disambiguation picked %v, want fossil-8m", got)
	}
	if got := findCorrectionTargetMatching(items, "jam tangan fossil", &wantAmt); got == nil || got.ID != "fossil-8m" {
		t.Errorf("token + amount match picked %v, want fossil-8m", got)
	}
	if got := findCorrectionTargetMatching(items, "sepatu lari", nil); got != nil {
		t.Errorf("unmatched fragment picked %v, want nil", got)
	}
}

func TestCorrectionChangeSummary(t *testing.T) {
	amount := func(v int64) *int64 { return &v }
	target := &TransactionDTO{Description: "Kopi susu", Amount: 18_000}

	got := correctionChangeSummary(correction{amount: amount(15_000)}, target)
	if !strings.Contains(got, "Rp18.000") || !strings.Contains(got, "Rp15.000") {
		t.Errorf("summary = %q, want old and new amounts", got)
	}

	got = correctionChangeSummary(correction{description: "Teh"}, target)
	if !strings.Contains(got, "Teh") {
		t.Errorf("summary = %q, want new description", got)
	}

	if got := correctionChangeSummary(correction{}, target); got != "" {
		t.Errorf("empty change summary = %q, want empty", got)
	}
}

// "ganti oli motor ke bengkel 150rb" is a purchase, not an edit: it is only
// treated as a correction when the target exists. Here "oli motor" matches
// nothing, so the caller falls through to the normal flow.
func TestCorrectionTargetNotFoundFallsThrough(t *testing.T) {
	corr := detectCorrection("ganti oli motor ke bengkel 150rb")
	if !corr.match || corr.target != "oli motor" {
		t.Fatalf("detectCorrection = %+v, want match with target %q", corr, "oli motor")
	}
	items := []TransactionDTO{
		{ID: "1", Description: "Kopi susu", Amount: 18_000},
	}
	if got := findCorrectionTargetMatching(items, corr.target, corr.targetAmount); got != nil {
		t.Errorf("target %q unexpectedly matched %v", corr.target, got)
	}
}
