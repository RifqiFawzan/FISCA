"use client";

import { useId, useState } from "react";
import Link from "next/link";
import { ChevronDown, ShieldCheck } from "lucide-react";

import type {
  DebtRatioMetric,
  EmergencyFundMetric,
  FinancialHealth,
  SavingsRateMetric,
} from "@/lib/api";
import { cn } from "@/lib/cn";
import { formatIDR, formatSignedIDR } from "@/lib/format";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Alert, RetryButton, Skeleton } from "@/components/ui/feedback";
import { Badge, Progress } from "@/components/ui/progress";

type BadgeTone = "neutral" | "primary" | "warning" | "danger" | "income";
type ProgressTone = "primary" | "warning" | "danger" | "income";

const OVERALL_META: Record<
  FinancialHealth["overallStatus"],
  { tone: BadgeTone; label: string; summary: string }
> = {
  strong: {
    tone: "income",
    label: "Sangat sehat",
    summary: "Dana darurat, beban tagihan, dan tabungan siklus berjalan berada di zona aman.",
  },
  fair: {
    tone: "primary",
    label: "Cukup sehat",
    summary: "Fondasi keuangan stabil, tetapi masih ada ruang penguatan cadangan atau tabungan.",
  },
  attention: {
    tone: "warning",
    label: "Perlu perhatian",
    summary: "Salah satu rasio cadangan, utang, atau tabungan mulai mendekati batas perhatian.",
  },
  critical: {
    tone: "danger",
    label: "Perlu tindakan",
    summary: "Ada tekanan pada dana darurat, beban tagihan, atau defisit kas pada siklus berjalan.",
  },
  insufficient_data: {
    tone: "neutral",
    label: "Data belum cukup",
    summary: "Catat pemasukan dan pengeluaran agar rasio kesehatan keuangan dapat dihitung.",
  },
};

const EMERGENCY_META: Record<
  EmergencyFundMetric["status"],
  { tone: BadgeTone; progress: ProgressTone; label: string }
> = {
  strong: { tone: "income", progress: "income", label: "Kuat" },
  adequate: { tone: "primary", progress: "primary", label: "Cukup" },
  low: { tone: "warning", progress: "warning", label: "Perlu ditambah" },
  critical: { tone: "danger", progress: "danger", label: "Kritis" },
  no_data: { tone: "neutral", progress: "primary", label: "Belum ada data" },
};

const DEBT_META: Record<
  DebtRatioMetric["status"],
  { tone: BadgeTone; progress: ProgressTone; label: string }
> = {
  debt_free: { tone: "income", progress: "income", label: "Bebas utang" },
  healthy: { tone: "primary", progress: "primary", label: "Sehat" },
  caution: { tone: "warning", progress: "warning", label: "Perlu waspada" },
  high: { tone: "danger", progress: "danger", label: "Beban tinggi" },
  no_income: { tone: "danger", progress: "danger", label: "Pemasukan belum tercatat" },
  no_data: { tone: "neutral", progress: "primary", label: "Belum ada data" },
};

const SAVINGS_META: Record<
  SavingsRateMetric["status"],
  { tone: BadgeTone; label: string }
> = {
  healthy: { tone: "income", label: "Sehat" },
  moderate: { tone: "primary", label: "Cukup" },
  low: { tone: "warning", label: "Rendah" },
  deficit: { tone: "danger", label: "Defisit" },
  no_income: { tone: "neutral", label: "Belum ada pemasukan" },
};

function formatRunway(months: number | null): string {
  if (months === null) return "Belum tersedia";
  if (months === 0) return "0 bulan";
  if (months < 0.1) return "< 0.1 bulan";
  return `${months.toFixed(1)} bulan`;
}

function formatRunwayShort(months: number | null): string {
  if (months === null) return "Belum ada";
  if (months === 0) return "0 bln";
  if (months < 0.1) return "< 0.1 bln";
  return `${months.toFixed(1)} bln`;
}

function formatRatioPercent(ratio: number | null): string {
  if (ratio === null) return "Belum tersedia";
  return `${(ratio * 100).toFixed(1)}%`;
}

function headerBasisText(data: FinancialHealth): string {
  if (data.completedCycles > 0) {
    return `${data.period.label} · ${data.completedCycles} siklus selesai`;
  }
  return `${data.period.label} · Estimasi siklus berjalan`;
}

function BenchmarkBar({
  value,
  tone,
  label,
  leftLabel,
  midLabel,
  rightLabel,
}: {
  value: number;
  tone: ProgressTone;
  label: string;
  leftLabel: string;
  midLabel: string;
  rightLabel: string;
}) {
  return (
    <div className="space-y-1.5">
      <div className="relative">
        <Progress value={value} tone={tone} label={label} />
        <span
          aria-hidden
          className="pointer-events-none absolute -top-0.5 bottom-0 left-1/2 h-3 w-0.5 -translate-x-1/2 rounded-full bg-foreground/75"
        />
      </div>
      <div className="flex items-center justify-between text-xs text-muted">
        <span>{leftLabel}</span>
        <span>{midLabel}</span>
        <span>{rightLabel}</span>
      </div>
    </div>
  );
}

export function FinancialHealthCard({
  data,
  loading,
  error,
  onRetry,
  id,
  className,
}: {
  data: FinancialHealth | null;
  loading: boolean;
  error: string | null;
  onRetry: () => void;
  id?: string;
  className?: string;
}) {
  const [showBasis, setShowBasis] = useState(false);
  const basisPanelId = useId();

  if (loading && !data) {
    return (
      <Card id={id} className={className}>
        <CardHeader
          title="Kesehatan keuangan"
          description="Memuat rasio dana darurat dan utang..."
          icon={<ShieldCheck className="size-5" aria-hidden />}
        />
        <CardBody className="space-y-3">
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            <Skeleton className="h-44" />
            <Skeleton className="h-44" />
          </div>
          <Skeleton className="h-16" />
        </CardBody>
      </Card>
    );
  }

  if (error && !data) {
    return (
      <Card id={id} className={className}>
        <CardHeader
          title="Kesehatan keuangan"
          icon={<ShieldCheck className="size-5" aria-hidden />}
        />
        <CardBody>
          <Alert
            tone="error"
            title="Metrik kesehatan keuangan gagal dimuat"
            action={<RetryButton onClick={onRetry} />}
          >
            {error}
          </Alert>
        </CardBody>
      </Card>
    );
  }

  if (!data) return null;

  const overall = OVERALL_META[data.overallStatus] ?? OVERALL_META.fair;
  const ef = data.emergencyFund;
  const dr = data.debtRatio;
  const sr = data.savingsRate;
  const efMeta = EMERGENCY_META[ef.status] ?? EMERGENCY_META.no_data;
  const drMeta = DEBT_META[dr.status] ?? DEBT_META.no_data;
  const srMeta = SAVINGS_META[sr.status] ?? SAVINGS_META.no_income;

  const efProgress =
    ef.runwayMonths !== null && ef.targetMonths > 0
      ? Math.min(1, ef.runwayMonths / ef.targetMonths)
      : 0;

  const dtiScaleMax = dr.healthyThreshold > 0 ? dr.healthyThreshold * 2 : 0.6;
  const drProgress =
    dr.debtToIncomeRatio !== null
      ? Math.min(1, dr.debtToIncomeRatio / dtiScaleMax)
      : 0;

  return (
    <Card id={id} className={className}>
      <CardHeader
        title="Kesehatan keuangan"
        description={headerBasisText(data)}
        icon={<ShieldCheck className="size-5" aria-hidden />}
        action={<Badge tone={overall.tone}>{overall.label}</Badge>}
      />
      <CardBody className="space-y-4">
        <p className="text-xs leading-5 text-muted">{overall.summary}</p>

        <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
          <div className="flex flex-col justify-between rounded-lg border border-line bg-surface-low p-4">
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-semibold text-foreground">
                  Dana darurat (runway)
                </h3>
                <Badge tone={efMeta.tone}>{efMeta.label}</Badge>
              </div>

              <p
                className={cn(
                  "financial text-xl font-bold sm:text-2xl",
                  ef.status === "strong" || ef.status === "adequate"
                    ? "text-income"
                    : ef.status === "low"
                      ? "text-warning"
                      : ef.status === "critical"
                        ? "text-danger"
                        : "text-foreground",
                )}
              >
                {formatRunway(ef.runwayMonths)}
              </p>

              <BenchmarkBar
                value={efProgress}
                tone={efMeta.progress}
                label="Rasio ketahanan dana darurat terhadap target 6 bulan"
                leftLabel="0"
                midLabel="3 bln min"
                rightLabel={`${ef.targetMonths} bln target`}
              />

              <dl className="space-y-1.5 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-muted">Dana likuid aktif</dt>
                  <dd className="financial font-semibold text-foreground">
                    {formatIDR(ef.liquidBalance)}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-muted">Rata-rata keluar / bln</dt>
                  <dd className="financial font-semibold text-foreground">
                    {ef.averageMonthlyExpense > 0
                      ? formatIDR(ef.averageMonthlyExpense)
                      : "Belum ada"}
                  </dd>
                </div>
              </dl>

              {ef.recommendedFund > 0 ? (
                <p className="text-xs leading-5 text-muted">
                  {ef.shortfall > 0
                    ? `Kurang ${formatIDR(ef.shortfall)} untuk mencapai target ${ef.targetMonths} bulan (${formatIDR(ef.recommendedFund)}).`
                    : `Target ${ef.targetMonths} bulan (${formatIDR(ef.recommendedFund)}) sudah terpenuhi.`}
                </p>
              ) : (
                <p className="text-xs leading-5 text-muted">
                  Catat pengeluaran rutin untuk menghitung estimasi ketahanan dana darurat.
                </p>
              )}
            </div>

            <div className="mt-2 border-t border-line pt-1">
              <Link
                href={ef.status === "no_data" ? "/assistant" : "/savings"}
                className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
              >
                {ef.status === "no_data" ? "Catat transaksi" : "Atur target tabungan"}
              </Link>
            </div>
          </div>

          <div className="flex flex-col justify-between rounded-lg border border-line bg-surface-low p-4">
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-semibold text-foreground">
                  Rasio utang terhadap pemasukan
                </h3>
                <Badge tone={drMeta.tone}>{drMeta.label}</Badge>
              </div>

              <p
                className={cn(
                  "financial text-xl font-bold sm:text-2xl",
                  dr.status === "debt_free" || dr.status === "healthy"
                    ? "text-income"
                    : dr.status === "caution"
                      ? "text-warning"
                      : dr.status === "high" || dr.status === "no_income"
                        ? "text-danger"
                        : "text-foreground",
                )}
              >
                {dr.status === "no_income"
                  ? "Pemasukan Rp0"
                  : formatRatioPercent(dr.debtToIncomeRatio)}
              </p>

              <BenchmarkBar
                value={drProgress}
                tone={drMeta.progress}
                label="Rasio tagihan belum lunas terhadap pemasukan bulanan"
                leftLabel="0%"
                midLabel={`${Math.round(dr.healthyThreshold * 100)}% batas sehat`}
                rightLabel={`${Math.round(dtiScaleMax * 100)}%+`}
              />

              <dl className="space-y-1.5 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-muted">Kewajiban belum lunas</dt>
                  <dd className="financial font-semibold text-foreground">
                    {formatIDR(dr.totalUnpaidPayables)} ({dr.unpaidPayableCount} tagihan)
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-muted">Rata-rata masuk / bln</dt>
                  <dd className="financial font-semibold text-foreground">
                    {dr.averageMonthlyIncome > 0
                      ? formatIDR(dr.averageMonthlyIncome)
                      : "Belum ada"}
                  </dd>
                </div>
              </dl>

              {dr.overduePayableCount > 0 ? (
                <p className="text-xs font-medium leading-5 text-danger">
                  {dr.overduePayableCount} tagihan lewat jatuh tempo ({formatIDR(dr.overduePayables)}).
                </p>
              ) : dr.currentCyclePayables > 0 ? (
                <p className="text-xs leading-5 text-muted">
                  Jatuh tempo pada siklus ini: {formatIDR(dr.currentCyclePayables)}.
                </p>
              ) : (
                <p className="text-xs leading-5 text-muted">
                  Tidak ada tagihan payable belum lunas yang jatuh tempo pada siklus ini.
                </p>
              )}
            </div>

            <div className="mt-2 border-t border-line pt-1">
              <Link
                href="/invoices"
                className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
              >
                Kelola tagihan
              </Link>
            </div>
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface-low px-4 py-3">
          <div className="min-w-0">
            <p className="text-xs font-semibold text-foreground">
              Rasio tabungan siklus ini · Target &gt;= {Math.round(sr.targetRate * 100)}%
            </p>
            <p className="financial mt-0.5 text-xs text-muted">
              {sr.periodIncome > 0
                ? `Bersih ${formatSignedIDR(sr.periodNet)} dari pemasukan ${formatIDR(sr.periodIncome)}`
                : "Catat pemasukan di siklus ini untuk menghitung rasio tabungan."}
            </p>
          </div>
          <div className="flex shrink-0 items-center gap-2.5">
            <span className="financial text-base font-bold text-foreground">
              {formatRatioPercent(sr.rate)}
            </span>
            <Badge tone={srMeta.tone}>{srMeta.label}</Badge>
          </div>
        </div>

        <div className="space-y-2">
          <button
            type="button"
            onClick={() => setShowBasis((open) => !open)}
            aria-expanded={showBasis}
            aria-controls={basisPanelId}
            className="inline-flex min-h-11 w-full items-center justify-between gap-3 rounded-lg border border-line bg-surface-low px-3.5 py-2.5 text-left text-xs font-semibold text-foreground transition-colors hover:bg-surface-high"
          >
            <span>
              Dasar perhitungan &amp; keterbatasan (
              {data.sufficientData ? "Cukup data historis" : "Data awal"})
            </span>
            <ChevronDown
              aria-hidden
              className={cn(
                "size-4 shrink-0 text-muted transition-transform duration-150",
                showBasis && "rotate-180",
              )}
            />
          </button>

          {showBasis ? (
            <div
              id={basisPanelId}
              className="space-y-3 rounded-lg border border-line bg-surface-low px-4 py-3 text-xs leading-5 text-muted"
            >
              <div>
                <p className="font-semibold text-foreground">Dasar perhitungan</p>
                <ul className="mt-1 list-inside list-disc space-y-1">
                  {data.assumptions.map((item) => (
                    <li key={item}>{item}</li>
                  ))}
                </ul>
              </div>
              <div>
                <p className="font-semibold text-foreground">Keterbatasan data</p>
                <ul className="mt-1 list-inside list-disc space-y-1">
                  {data.limitations.map((item) => (
                    <li key={item}>{item}</li>
                  ))}
                </ul>
              </div>
            </div>
          ) : null}
        </div>
      </CardBody>
    </Card>
  );
}

export function FinancialHealthCompactCard({
  data,
  loading,
  error,
  onRetry,
}: {
  data: FinancialHealth | null;
  loading: boolean;
  error: string | null;
  onRetry: () => void;
}) {
  if (loading && !data) {
    return (
      <Card>
        <CardHeader
          title="Kesehatan keuangan"
          description="Dana darurat & rasio utang"
          icon={<ShieldCheck className="size-5" aria-hidden />}
        />
        <CardBody className="space-y-3">
          <Skeleton className="h-20" />
        </CardBody>
      </Card>
    );
  }

  if (error && !data) {
    return (
      <Card>
        <CardHeader
          title="Kesehatan keuangan"
          icon={<ShieldCheck className="size-5" aria-hidden />}
        />
        <CardBody>
          <Alert
            tone="error"
            title="Gagal memuat metrik kesehatan"
            action={<RetryButton onClick={onRetry} />}
          >
            {error}
          </Alert>
        </CardBody>
      </Card>
    );
  }

  if (!data) return null;

  const overall = OVERALL_META[data.overallStatus] ?? OVERALL_META.fair;
  const ef = data.emergencyFund;
  const dr = data.debtRatio;
  const efMeta = EMERGENCY_META[ef.status] ?? EMERGENCY_META.no_data;
  const drMeta = DEBT_META[dr.status] ?? DEBT_META.no_data;

  const debtShortValue =
    dr.status === "no_income"
      ? "Pemasukan Rp0"
      : dr.debtToIncomeRatio === null
        ? "Belum ada"
        : `${(dr.debtToIncomeRatio * 100).toFixed(1)}%`;

  return (
    <Card>
      <CardHeader
        title="Kesehatan keuangan"
        description={
          data.sufficientData
            ? `Basis ${data.completedCycles} siklus selesai`
            : "Estimasi awal siklus berjalan"
        }
        icon={<ShieldCheck className="size-5" aria-hidden />}
        action={
          <Link
            href="/reports#kesehatan-keuangan"
            className="inline-flex min-h-11 min-w-11 items-center justify-end text-xs font-semibold text-primary hover:underline"
          >
            Lihat detail
          </Link>
        }
      />
      <CardBody className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Badge tone={overall.tone}>{overall.label}</Badge>
          <span className="text-xs text-muted">{data.period.label}</span>
        </div>

        <div className="grid grid-cols-1 gap-2.5 min-[420px]:grid-cols-2">
          <div className="rounded-lg border border-line bg-surface-low px-3 py-2.5">
            <p className="text-xs text-muted">Dana darurat</p>
            <p className="financial mt-1 text-base font-bold text-foreground">
              {formatRunwayShort(ef.runwayMonths)}
            </p>
            <p className="mt-0.5 text-xs text-muted">{efMeta.label}</p>
          </div>
          <div className="rounded-lg border border-line bg-surface-low px-3 py-2.5">
            <p className="text-xs text-muted">Rasio utang</p>
            <p className="financial mt-1 text-base font-bold text-foreground">
              {debtShortValue}
            </p>
            <p className="mt-0.5 text-xs text-muted">{drMeta.label}</p>
          </div>
        </div>

        {data.overallStatus === "insufficient_data" ? (
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2">
            <p className="text-xs text-muted">
              Belum ada cukup data pemasukan dan pengeluaran.
            </p>
            <Link
              href="/assistant"
              className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
            >
              Catat transaksi
            </Link>
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}
