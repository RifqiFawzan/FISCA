"use client";

import { useState } from "react";
import Link from "next/link";
import { Download, FileSpreadsheet, FileText } from "lucide-react";

import { api, errorMessage } from "@/lib/api";
import type {
  Account,
  Category,
  TransactionExportFormat,
} from "@/lib/api";
import { cn } from "@/lib/cn";
import { Button } from "@/components/ui/button";
import { Alert } from "@/components/ui/feedback";
import { Field, Select } from "@/components/ui/field";
import { Segmented } from "@/components/ui/segmented";
import { Sheet } from "@/components/ui/sheet";

type ExportTypeScope = "" | "expense" | "income" | "transfer";

export type MonthlyExportGroup = {
  label: string;
  options: { value: string; label: string }[];
};

const SHORT_MONTHS = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "Mei",
  "Jun",
  "Jul",
  "Agu",
  "Sep",
  "Okt",
  "Nov",
  "Des",
] as const;

const FULL_MONTHS = [
  "Januari",
  "Februari",
  "Maret",
  "April",
  "Mei",
  "Juni",
  "Juli",
  "Agustus",
  "September",
  "Oktober",
  "November",
  "Desember",
] as const;

function pad2(n: number): string {
  return String(n).padStart(2, "0");
}

function toISODate(d: Date): string {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

function toMonthKey(d: Date): string {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}`;
}

function formatCycleRangeLabel(start: Date, end: Date): string {
  if (start.getFullYear() === end.getFullYear()) {
    return `${start.getDate()} ${SHORT_MONTHS[start.getMonth()]} - ${end.getDate()} ${SHORT_MONTHS[end.getMonth()]} ${end.getFullYear()}`;
  }
  return `${start.getDate()} ${SHORT_MONTHS[start.getMonth()]} ${start.getFullYear()} - ${end.getDate()} ${SHORT_MONTHS[end.getMonth()]} ${end.getFullYear()}`;
}

/**
 * Builds monthly export period options for the last 12 months or payday cycles,
 * matching backend period.ParseWithPayday ranges.
 */
export function buildMonthlyExportOptions(
  paydayDay: number,
  now = new Date(),
): MonthlyExportGroup[] {
  const normalizedPayday = paydayDay >= 2 && paydayDay <= 28 ? Math.floor(paydayDay) : 1;

  if (normalizedPayday === 1) {
    const monthlyOptions: { value: string; label: string }[] = [];
    for (let i = 0; i < 12; i++) {
      const start = new Date(now.getFullYear(), now.getMonth() - i, 1);
      const baseLabel = `${FULL_MONTHS[start.getMonth()]} ${start.getFullYear()}`;
      if (i === 0) {
        monthlyOptions.push({ value: "this_month", label: `${baseLabel} (Bulan ini)` });
      } else if (i === 1) {
        monthlyOptions.push({ value: "last_month", label: `${baseLabel} (Bulan lalu)` });
      } else {
        monthlyOptions.push({ value: toMonthKey(start), label: baseLabel });
      }
    }
    return [
      { label: "Per bulan kalender", options: monthlyOptions },
      {
        label: "Rentang lain",
        options: [
          { value: "30d", label: "30 hari terakhir" },
          { value: "90d", label: "90 hari terakhir" },
          { value: "this_year", label: `Tahun ${now.getFullYear()}` },
        ],
      },
    ];
  }

  const baseStart =
    now.getDate() >= normalizedPayday
      ? new Date(now.getFullYear(), now.getMonth(), normalizedPayday)
      : new Date(now.getFullYear(), now.getMonth() - 1, normalizedPayday);

  const cycleOptions: { value: string; label: string }[] = [];
  for (let i = 0; i < 12; i++) {
    const start = new Date(baseStart.getFullYear(), baseStart.getMonth() - i, normalizedPayday);
    const nextStart = new Date(start.getFullYear(), start.getMonth() + 1, normalizedPayday);
    const end = new Date(nextStart.getFullYear(), nextStart.getMonth(), nextStart.getDate() - 1);
    const rangeLabel = formatCycleRangeLabel(start, end);
    if (i === 0) {
      cycleOptions.push({ value: "this_month", label: `${rangeLabel} (Siklus ini)` });
    } else if (i === 1) {
      cycleOptions.push({ value: "last_month", label: `${rangeLabel} (Siklus lalu)` });
    } else {
      cycleOptions.push({
        value: `${toISODate(start)}..${toISODate(end)}`,
        label: rangeLabel,
      });
    }
  }

  const calendarOptions: { value: string; label: string }[] = [];
  for (let i = 0; i < 6; i++) {
    const start = new Date(now.getFullYear(), now.getMonth() - i, 1);
    calendarOptions.push({
      value: toMonthKey(start),
      label: `${FULL_MONTHS[start.getMonth()]} ${start.getFullYear()}`,
    });
  }

  return [
    { label: `Siklus gajian (mulai tgl ${normalizedPayday})`, options: cycleOptions },
    { label: "Bulan kalender penuh", options: calendarOptions },
    {
      label: "Rentang lain",
      options: [
        { value: "30d", label: "30 hari terakhir" },
        { value: "90d", label: "90 hari terakhir" },
        { value: "this_year", label: `Tahun ${now.getFullYear()}` },
      ],
    },
  ];
}

export function ExportExpensesSheet({
  open,
  onClose,
  paydayDay = 1,
  initialPeriod = "this_month",
  defaultType = "expense",
  accounts,
  categories,
}: {
  open: boolean;
  onClose: () => void;
  paydayDay?: number;
  initialPeriod?: string;
  defaultType?: ExportTypeScope;
  accounts: Account[];
  categories: Category[];
}) {
  if (!open) return null;

  return (
    <ExportExpensesDialog
      key={`${initialPeriod}:${defaultType}:${paydayDay}`}
      onClose={onClose}
      paydayDay={paydayDay}
      initialPeriod={initialPeriod}
      defaultType={defaultType}
      accounts={accounts}
      categories={categories}
    />
  );
}

function ExportExpensesDialog({
  onClose,
  paydayDay,
  initialPeriod,
  defaultType,
  accounts,
  categories,
}: {
  onClose: () => void;
  paydayDay: number;
  initialPeriod: string;
  defaultType: ExportTypeScope;
  accounts: Account[];
  categories: Category[];
}) {
  const groups = buildMonthlyExportOptions(paydayDay);
  const availableValues = new Set(groups.flatMap((g) => g.options.map((o) => o.value)));
  const startingPeriod = availableValues.has(initialPeriod) ? initialPeriod : "this_month";

  const [period, setPeriod] = useState(startingPeriod);
  const [txType, setTxType] = useState<ExportTypeScope>(defaultType);
  const [format, setFormat] = useState<TransactionExportFormat>("xlsx");
  const [categoryId, setCategoryId] = useState("");
  const [accountId, setAccountId] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState<string | null>(null);

  const normalizedPayday = paydayDay >= 2 && paydayDay <= 28 ? Math.floor(paydayDay) : 1;

  const visibleCategories = categories.filter((c) => {
    if (txType === "transfer") return false;
    if (txType === "expense" || txType === "income") return c.kind === txType;
    return true;
  });

  function handleTypeChange(nextType: ExportTypeScope) {
    setTxType(nextType);
    if (nextType === "transfer") {
      setCategoryId("");
      return;
    }
    if (categoryId) {
      const selected = categories.find((c) => c.id === categoryId);
      if (!selected || (nextType !== "" && selected.kind !== nextType)) {
        setCategoryId("");
      }
    }
  }

  async function handleDownload() {
    setPending(true);
    setError(null);
    setSuccess(null);
    try {
      const result = await api.transactions.export({
        format,
        period,
        type: txType || undefined,
        categoryId: categoryId || undefined,
        accountId: accountId || undefined,
      });

      const objectUrl = URL.createObjectURL(result.blob);
      const anchor = document.createElement("a");
      anchor.href = objectUrl;
      anchor.download = result.filename;
      document.body.appendChild(anchor);
      anchor.click();
      anchor.remove();
      window.setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);

      const countNote =
        result.rowCount !== null
          ? result.rowCount === 0
            ? " (0 transaksi pada periode ini)"
            : ` (${result.rowCount} transaksi)`
          : "";
      setSuccess(`Berkas ${result.filename} berhasil diunduh${countNote}.`);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setPending(false);
    }
  }

  return (
    <Sheet
      open
      onClose={onClose}
      title="Ekspor data transaksi"
      description="Unduh laporan per bulan atau siklus gajian ke Excel atau CSV."
      footer={
        <div className="flex items-center justify-end gap-2">
          <Button variant="ghost" onClick={onClose} disabled={pending}>
            Tutup
          </Button>
          <Button
            variant="primary"
            loading={pending}
            icon={<Download className="size-4" aria-hidden />}
            onClick={handleDownload}
          >
            {format === "xlsx" ? "Unduh Excel (.xlsx)" : "Unduh CSV (.csv)"}
          </Button>
        </div>
      }
    >
      <div className="space-y-4">
        {normalizedPayday > 1 ? (
          <div className="flex items-center justify-between gap-3 rounded-lg border border-line bg-surface-low px-3 py-2.5 text-xs">
            <span className="text-muted">
              Siklus gajian aktif:{" "}
              <strong className="font-semibold text-foreground">
                tanggal {normalizedPayday}
              </strong>
            </span>
            <Link
              href="/profile"
              onClick={onClose}
              className="-my-1.5 -mr-2 inline-flex min-h-11 items-center px-2 font-semibold text-primary hover:underline"
            >
              Ubah
            </Link>
          </div>
        ) : null}

        <Field label="Bulan / siklus" htmlFor="export-period">
          <Select
            id="export-period"
            value={period}
            onChange={(event) => setPeriod(event.target.value)}
          >
            {groups.map((group) => (
              <optgroup key={group.label} label={group.label}>
                {group.options.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </optgroup>
            ))}
          </Select>
        </Field>

        <Field label="Cakupan data">
          <Segmented<ExportTypeScope>
            value={txType}
            onChange={handleTypeChange}
            size="sm"
            className="w-full"
            options={[
              { value: "expense", label: "Pengeluaran" },
              { value: "", label: "Semua" },
              { value: "income", label: "Pemasukan" },
              { value: "transfer", label: "Transfer" },
            ]}
          />
        </Field>

        <Field label="Format berkas">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <button
              type="button"
              aria-pressed={format === "xlsx"}
              onClick={() => setFormat("xlsx")}
              className={cn(
                "flex min-h-11 items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors",
                format === "xlsx"
                  ? "border-primary/60 bg-primary/10 text-foreground"
                  : "border-line bg-surface-low text-foreground hover:border-line-strong hover:bg-surface-high",
              )}
            >
              <FileSpreadsheet
                className={cn(
                  "mt-0.5 size-4 shrink-0",
                  format === "xlsx" ? "text-primary" : "text-muted",
                )}
                aria-hidden
              />
              <span className="min-w-0">
                <span className="block text-sm font-semibold">Excel (.xlsx)</span>
                <span className="block text-xs text-muted">
                  Ringkasan kategori + tabel transaksi
                </span>
              </span>
            </button>

            <button
              type="button"
              aria-pressed={format === "csv"}
              onClick={() => setFormat("csv")}
              className={cn(
                "flex min-h-11 items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors",
                format === "csv"
                  ? "border-primary/60 bg-primary/10 text-foreground"
                  : "border-line bg-surface-low text-foreground hover:border-line-strong hover:bg-surface-high",
              )}
            >
              <FileText
                className={cn(
                  "mt-0.5 size-4 shrink-0",
                  format === "csv" ? "text-primary" : "text-muted",
                )}
                aria-hidden
              />
              <span className="min-w-0">
                <span className="block text-sm font-semibold">CSV (.csv)</span>
                <span className="block text-xs text-muted">
                  Teks UTF-8 untuk Sheets atau backup
                </span>
              </span>
            </button>
          </div>
        </Field>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="Kategori" htmlFor="export-category">
            <Select
              id="export-category"
              value={categoryId}
              disabled={txType === "transfer"}
              onChange={(event) => setCategoryId(event.target.value)}
            >
              <option value="">
                {txType === "transfer" ? "Tidak berlaku untuk transfer" : "Semua kategori"}
              </option>
              {visibleCategories.map((cat) => (
                <option key={cat.id} value={cat.id}>
                  {cat.name}
                </option>
              ))}
            </Select>
          </Field>

          <Field label="Akun" htmlFor="export-account">
            <Select
              id="export-account"
              value={accountId}
              onChange={(event) => setAccountId(event.target.value)}
            >
              <option value="">Semua akun</option>
              {accounts.map((acc) => (
                <option key={acc.id} value={acc.id}>
                  {acc.name}
                  {acc.isDefault ? " (utama)" : ""}
                </option>
              ))}
            </Select>
          </Field>
        </div>

        {error ? <Alert tone="error">{error}</Alert> : null}
        {success ? <Alert tone="success">{success}</Alert> : null}
      </div>
    </Sheet>
  );
}
