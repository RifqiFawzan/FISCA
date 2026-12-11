"use client";

import { useState } from "react";
import Link from "next/link";
import { AlertTriangle, ArrowDownRight, ArrowUpRight, ChartNoAxesColumn, Download } from "lucide-react";

import { api, useHasToken } from "@/lib/api";
import { useApi } from "@/lib/use-api";
import {
  formatCompact,
  formatDayMonth,
  formatIDR,
  formatMonthLabel,
  formatSignedIDR,
} from "@/lib/format";
import { PageHeader } from "@/components/ui/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Alert, RetryButton, Skeleton } from "@/components/ui/feedback";
import { Segmented, periodOptionsFor } from "@/components/ui/segmented";
import { EmptyState } from "@/components/ui/empty-state";
import { Badge } from "@/components/ui/progress";
import { BurnRateCard } from "@/components/finance/burn-rate-card";
import { CashflowAlertBanner } from "@/components/finance/alerts-center-card";
import { ExportExpensesSheet } from "@/components/finance/export-expenses-sheet";
import { FinancialHealthCard } from "@/components/finance/financial-health-card";
import { TransactionList } from "@/components/finance/transaction-row";

export function ReportsView() {
  const [period, setPeriod] = useState("this_month");
  const [exportOpen, setExportOpen] = useState(false);

  const summary = useApi(() => api.analytics.summary(period), `reports:summary:${period}`);
  const me = useApi(() => api.me.get(), "me", { staleTimeMs: 60_000 });
  const accounts = useApi(() => api.accounts.list(), "accounts", { staleTimeMs: 60_000 });
  const categories = useApi(() => api.categories.list(), "categories", { staleTimeMs: 60_000 });
  const cashFlow = useApi(
    () => api.analytics.cashFlow({ period, bucket: "day" }),
    `reports:cashflow:${period}`,
  );
  const comparison = useApi(
    () => api.analytics.comparison(period),
    `reports:comparison:${period}`,
  );
  const forecast = useApi(() => api.analytics.cashFlowForecast(), "reports:forecast", {
    staleTimeMs: 30_000,
  });
  const health = useApi(() => api.analytics.financialHealth(), "analytics:financial-health", {
    staleTimeMs: 30_000,
  });
  const alerts = useApi(() => api.analytics.alerts(), "analytics:alerts", {
    staleTimeMs: 30_000,
  });
  const largest = useApi(
    () => api.analytics.largest({ period, limit: 5 }),
    `reports:largest:${period}`,
  );
  const unusual = useApi(() => api.analytics.unusual({ period }), `reports:unusual:${period}`);

  const authed = useHasToken();

  if (!authed) {
    return (
      <div className="space-y-6">
        <PageHeader title="Laporan" />
        <Alert tone="warning">
          <Link href="/login" className="underline">
            Masuk
          </Link>{" "}
          untuk melanjutkan.
        </Alert>
      </div>
    );
  }

  const sumData = summary.data;
  const cfData = cashFlow.data;
  const compData = comparison.data;
  const fcData = forecast.data;
  const largestData = largest.data;
  const unusualData = unusual.data;
  const paydayDay = me.data?.paydayDay ?? sumData?.burnRate?.paydayDay ?? 1;
  const periodOptions = periodOptionsFor(paydayDay);

  const savingsRate =
    sumData && sumData.summary.income > 0
      ? sumData.summary.net / sumData.summary.income
      : null;
  const previousSummary = sumData?.previous;
  const previousRate =
    previousSummary && previousSummary.income > 0
      ? previousSummary.net / previousSummary.income
      : null;
  const savingsRateDeltaPts =
    savingsRate !== null && previousRate !== null
      ? (savingsRate - previousRate) * 100
      : null;

  return (
    <div className="space-y-5">
      <PageHeader
        title="Laporan"
        description="Pahami ke mana uang Anda pergi."
        action={
          <div className="flex items-center gap-2">
            <Segmented
              value={period}
              onChange={setPeriod}
              options={periodOptions}
              size="sm"
              className="max-lg:hidden"
            />
            <Button
              variant="secondary"
              size="sm"
              icon={<Download className="size-4" aria-hidden />}
              onClick={() => setExportOpen(true)}
            >
              Ekspor
            </Button>
          </div>
        }
      />

      <Segmented
        value={period}
        onChange={setPeriod}
        options={periodOptions}
        size="sm"
        className="w-full sm:w-auto lg:hidden"
      />

      {summary.loading && !sumData ? (
        <div className="space-y-4">
          <Skeleton className="h-32" />
          <Skeleton className="h-64" />
          <Skeleton className="h-56" />
        </div>
      ) : summary.error && !sumData ? (
        <Alert
          tone="error"
          title="Laporan gagal dimuat"
          action={<RetryButton onClick={summary.reload} />}
        >
          {summary.error}
        </Alert>
      ) : sumData ? (
        <>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
            <SummaryCard
              label="Pemasukan"
              value={sumData.summary.income}
              delta={sumData.delta.income}
              tone="income"
            />
            <SummaryCard
              label="Pengeluaran"
              value={sumData.summary.expense}
              delta={sumData.delta.expense}
              tone="expense"
            />
            <SummaryCard
              label="Arus kas bersih"
              value={sumData.summary.net}
              delta={sumData.delta.net}
              tone={sumData.summary.net >= 0 ? "income" : "expense"}
            />
            <Card>
              <CardBody>
                <p className="text-xs font-medium text-muted">Rasio tabungan</p>
                <p className="financial mt-1.5 text-xl font-bold sm:text-2xl">
                  {savingsRate === null ? "–" : `${(savingsRate * 100).toFixed(1)}%`}
                </p>
                <p
                  className={`mt-1.5 text-xs font-medium ${
                    savingsRateDeltaPts === null
                      ? "text-muted"
                      : savingsRateDeltaPts >= 0
                        ? "text-income"
                        : "text-expense"
                  }`}
                >
                  {savingsRateDeltaPts !== null
                    ? `${savingsRateDeltaPts >= 0 ? "+" : ""}${savingsRateDeltaPts.toFixed(1)} pt vs periode lalu`
                    : `Net dibagi pemasukan · ${sumData.period.label}`}
                </p>
              </CardBody>
            </Card>
          </div>

          <CashflowAlertBanner
            data={alerts.data}
            error={alerts.error}
            onRetry={alerts.reload}
          />

          {sumData.burnRate ? (
            <BurnRateCard
              id="burn-rate"
              className="scroll-mt-6"
              data={sumData.burnRate}
            />
          ) : null}

          <FinancialHealthCard
            id="kesehatan-keuangan"
            className="scroll-mt-6"
            data={health.data}
            loading={health.loading}
            error={health.error}
            onRetry={health.reload}
          />

          <div className="grid grid-cols-1 gap-5 xl:grid-cols-12 xl:items-start">
            <div className="flex min-w-0 flex-col gap-5 xl:col-span-8">
              <Card>
                <CardHeader
                  title="Arus kas"
                  description={
                    cfData
                      ? `${sumData.period.label} · per ${cfData.bucket === "day" ? "hari" : cfData.bucket === "week" ? "minggu" : "bulan"}`
                      : sumData.period.label
                  }
                />
                <CardBody>
                  {cashFlow.loading && !cfData ? (
                    <Skeleton className="h-44" />
                  ) : cashFlow.error && !cfData ? (
                    <Alert tone="error" action={<RetryButton onClick={cashFlow.reload} />}>
                      {cashFlow.error}
                    </Alert>
                  ) : cfData && cfData.points.length > 0 ? (
                    <CashFlowChart
                      points={cfData.points.map((point) => ({
                        label: formatDayMonth(point.bucketStart),
                        income: point.income,
                        expense: point.expense,
                      }))}
                    />
                  ) : (
                    <p className="py-6 text-center text-sm text-muted">Belum ada arus kas pada periode ini.</p>
                  )}
                </CardBody>
              </Card>

              <div className="grid grid-cols-1 gap-4 lg:grid-cols-2 xl:grid-cols-1">
                <Card>
                  <CardHeader title="Pengeluaran per kategori" description={sumData.period.label} />
                  <CardBody>
                    {sumData.categories.length > 0 ? (
                      <ul className="space-y-3">
                        {sumData.categories.map((category) => (
                          <li key={category.categoryId ?? category.name}>
                            <div className="mb-1 flex items-baseline justify-between gap-3 text-sm">
                              <span className="flex min-w-0 items-center gap-2">
                                <span
                                  aria-hidden
                                  className="size-2.5 shrink-0 rounded-full"
                                  style={{ backgroundColor: category.color || "#4EDEA3" }}
                                />
                                <span className="truncate">{category.name}</span>
                                <span className="shrink-0 text-xs text-muted">
                                  {(category.percent * 100).toFixed(0)}%
                                </span>
                              </span>
                              <span className="financial shrink-0 font-semibold">
                                {formatIDR(category.total)}
                              </span>
                            </div>
                            <div className="h-1.5 overflow-hidden rounded-full bg-surface-high">
                              <div
                                className="h-full rounded-full"
                                style={{
                                  width: `${Math.min(100, category.percent * 100)}%`,
                                  backgroundColor: category.color || "#4EDEA3",
                                }}
                              />
                            </div>
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="py-4 text-sm text-muted">Belum ada pengeluaran.</p>
                    )}
                  </CardBody>
                </Card>

                <Card>
                  <CardHeader title="Tren bulanan" description="12 bulan terakhir" />
                  <CardBody>
                    {sumData.monthlyTrend.length > 0 ? (
                      <div className="flex h-40 items-end gap-1.5">
                        {sumData.monthlyTrend.slice(-12).map((month) => {
                          const max = Math.max(
                            1,
                            ...sumData.monthlyTrend.map((m) => Math.max(m.income, m.expense)),
                          );
                          return (
                            <div key={month.month} className="flex min-w-0 flex-1 flex-col items-center gap-1">
                              <div className="flex h-32 w-full items-end justify-center gap-0.5">
                                <div
                                  title={`Pemasukan ${formatIDR(month.income)}`}
                                  className="w-1/2 rounded-t-sm bg-income/80"
                                  style={{ height: `${Math.max(2, (month.income / max) * 100)}%` }}
                                />
                                <div
                                  title={`Pengeluaran ${formatIDR(month.expense)}`}
                                  className="w-1/2 rounded-t-sm bg-expense/80"
                                  style={{ height: `${Math.max(2, (month.expense / max) * 100)}%` }}
                                />
                              </div>
                              <span className="w-full truncate text-center text-[9px] text-muted">
                                {formatMonthLabel(month.month).replace(" ", "'")}
                              </span>
                            </div>
                          );
                        })}
                      </div>
                    ) : (
                      <p className="py-4 text-sm text-muted">Belum ada data tren.</p>
                    )}
                    <div className="mt-3 flex items-center gap-4 text-[11px] text-muted">
                      <span className="flex items-center gap-1.5">
                        <span className="size-2 rounded-sm bg-income" /> Pemasukan
                      </span>
                      <span className="flex items-center gap-1.5">
                        <span className="size-2 rounded-sm bg-expense" /> Pengeluaran
                      </span>
                    </div>
                  </CardBody>
                </Card>
              </div>

              <Card>
                <CardHeader
                  title="Perbandingan dengan periode sebelumnya"
                  description={
                    compData
                      ? `${compData.previousPeriod.label} dibanding ${compData.period.label}`
                      : sumData.period.label
                  }
                />
                <CardBody>
                  {comparison.loading && !compData ? (
                    <Skeleton className="h-32" />
                  ) : comparison.error && !compData ? (
                    <Alert tone="error" action={<RetryButton onClick={comparison.reload} />}>
                      {comparison.error}
                    </Alert>
                  ) : compData && compData.categories.length > 0 ? (
                    <ul className="divide-y divide-line">
                      {compData.categories.slice(0, 8).map((row) => (
                        <li key={row.categoryId ?? row.name} className="flex items-center justify-between gap-3 py-2.5 text-sm">
                          <span className="min-w-0 truncate">{row.name}</span>
                          <span className="financial shrink-0 text-muted">{formatIDR(row.current)}</span>
                          <span
                            className={`financial flex w-32 shrink-0 items-center justify-end gap-1 whitespace-nowrap font-semibold ${
                              row.delta > 0 ? "text-expense" : row.delta < 0 ? "text-income" : "text-muted"
                            }`}
                          >
                            {row.delta > 0 ? (
                              <ArrowUpRight className="size-3.5 shrink-0" aria-hidden />
                            ) : row.delta < 0 ? (
                              <ArrowDownRight className="size-3.5 shrink-0" aria-hidden />
                            ) : null}
                            {formatSignedIDR(row.delta)}
                          </span>
                        </li>
                      ))}
                    </ul>
                  ) : (
                    <p className="py-2 text-sm text-muted">Belum ada data pembanding.</p>
                  )}
                </CardBody>
              </Card>
            </div>

            <div className="flex min-w-0 flex-col gap-5 xl:col-span-4">

              <FundFlowCard
                income={sumData.summary.income}
                expense={sumData.summary.expense}
                net={sumData.summary.net}
                periodLabel={sumData.period.label}
              />

              <Card>
                <CardHeader
                  title={fcData ? `Estimasi cash flow ${fcData.period.label}` : "Estimasi cash flow"}
                  description={
                    fcData
                      ? `Rata-rata ${fcData.monthsAnalyzed} bulan dan invoice jatuh tempo`
                      : "Menghitung proyeksi bulan depan"
                  }
                  action={
                    fcData ? (
                      <Badge tone={fcData.sufficientData ? "primary" : "warning"}>
                        {fcData.sufficientData ? "Cukup data" : "Data terbatas"}
                      </Badge>
                    ) : undefined
                  }
                />
                <CardBody className="space-y-3">
                  {forecast.loading && !fcData ? (
                    <Skeleton className="h-28" />
                  ) : forecast.error && !fcData ? (
                    <Alert tone="error" action={<RetryButton onClick={forecast.reload} />}>
                      {forecast.error}
                    </Alert>
                  ) : fcData ? (
                    <>
                      <div className="grid grid-cols-3 gap-2">
                        <div className="rounded-lg border border-line bg-surface-low px-2.5 py-2">
                          <p className="text-[11px] text-muted">Masuk</p>
                          <p className="financial mt-0.5 truncate text-xs font-semibold text-income sm:text-sm">
                            {formatIDR(fcData.estimatedIncome)}
                          </p>
                        </div>
                        <div className="rounded-lg border border-line bg-surface-low px-2.5 py-2">
                          <p className="text-[11px] text-muted">Keluar</p>
                          <p className="financial mt-0.5 truncate text-xs font-semibold text-expense sm:text-sm">
                            {formatIDR(fcData.estimatedExpense)}
                          </p>
                        </div>
                        <div className="rounded-lg border border-line bg-surface-low px-2.5 py-2">
                          <p className="text-[11px] text-muted">Perkiraan bersih</p>
                          <p
                            className={`financial mt-0.5 truncate text-xs font-semibold sm:text-sm ${
                              fcData.estimatedNet >= 0 ? "text-income" : "text-expense"
                            }`}
                          >
                            {formatSignedIDR(fcData.estimatedNet)}
                          </p>
                        </div>
                      </div>
                      {(fcData.scheduledPayables > 0 || fcData.scheduledReceivables > 0) ? (
                        <p className="text-xs text-muted">
                          Termasuk invoice jatuh tempo bulan depan: tagihan{" "}
                          <span className="financial font-semibold text-foreground">
                            {formatIDR(fcData.scheduledPayables)}
                          </span>
                          , piutang{" "}
                          <span className="financial font-semibold text-income">
                            {formatIDR(fcData.scheduledReceivables)}
                          </span>
                          .
                        </p>
                      ) : null}
                      {fcData.limitations.length > 0 ? (
                        <p className="text-xs leading-5 text-muted">
                          {fcData.limitations[0]}
                        </p>
                      ) : null}
                    </>
                  ) : null}
                </CardBody>
              </Card>

              <div className="grid grid-cols-1 gap-4 lg:grid-cols-2 xl:grid-cols-1">
                <Card>
                  <CardHeader
                    title="Transaksi terbesar"
                    description={largestData?.period.label ?? sumData.period.label}
                  />
                  {largest.loading && !largestData ? (
                    <CardBody><Skeleton className="h-32" /></CardBody>
                  ) : largest.error && !largestData ? (
                    <CardBody>
                      <Alert tone="error" action={<RetryButton onClick={largest.reload} />}>
                        {largest.error}
                      </Alert>
                    </CardBody>
                  ) : largestData && largestData.items.length > 0 ? (
                    <TransactionList items={largestData.items} />
                  ) : (
                    <CardBody>
                      <p className="py-4 text-sm text-muted">Belum ada transaksi.</p>
                    </CardBody>
                  )}
                </Card>

                <Card>
                  <CardHeader
                    title="Pengeluaran tidak biasa"
                    description={unusualData?.method || "Analisis median + MAD"}
                  />
                  <CardBody>
                    {unusual.loading && !unusualData ? (
                      <Skeleton className="h-28" />
                    ) : unusual.error && !unusualData ? (
                      <Alert tone="error" action={<RetryButton onClick={unusual.reload} />}>
                        {unusual.error}
                      </Alert>
                    ) : unusualData && !unusualData.sufficientData ? (
                      <Alert tone="info" title="Data belum cukup">
                        {unusualData.limitations.join(" ") ||
                          "Butuh lebih banyak riwayat bulanan untuk mendeteksi anomali."}
                      </Alert>
                    ) : unusualData && unusualData.findings.length === 0 ? (
                      <p className="py-2 text-sm text-muted">
                        Tidak ada pengeluaran yang menyimpang dari pola {unusualData.monthsAnalyzed} bulan
                        terakhir.
                      </p>
                    ) : unusualData ? (
                      <ul className="space-y-2">
                        {unusualData.findings.map((finding) => (
                          <li key={finding.categoryId ?? finding.categoryName} className="rounded-lg border border-warning/25 bg-warning/5 px-3 py-2.5">
                            <p className="flex items-center gap-2 text-sm font-semibold">
                              <AlertTriangle className="size-4 text-warning" aria-hidden />
                              {finding.categoryName}
                              <Badge tone="warning">{finding.deviation.toFixed(1)}× median</Badge>
                            </p>
                            <p className="mt-1 text-xs leading-5 text-muted">{finding.message}</p>
                            <p className="financial mt-1 text-xs text-muted">
                              {formatIDR(finding.currentAmount)} vs median {formatIDR(finding.baselineMedian)}
                            </p>
                          </li>
                        ))}
                      </ul>
                    ) : null}
                  </CardBody>
                </Card>
              </div>
            </div>
          </div>

          <p className="pb-2 text-center text-xs text-muted-dim">
            Semua angka dihitung oleh server dari transaksi aktif. Periode: {sumData.period.label}.
          </p>
        </>
      ) : (
        <EmptyState icon={ChartNoAxesColumn} title="Belum ada laporan" description="Mulai catat transaksi lewat Asisten." action={<Link href="/assistant" className="text-sm font-semibold text-primary">Buka Asisten →</Link>} />
      )}

      <ExportExpensesSheet
        open={exportOpen}
        onClose={() => setExportOpen(false)}
        paydayDay={paydayDay}
        initialPeriod={period}
        defaultType="expense"
        accounts={accounts.data ?? []}
        categories={categories.data ?? []}
      />
    </div>
  );
}

function SummaryCard({
  label,
  value,
  delta,
  tone,
}: {
  label: string;
  value: number;
  delta: number;
  tone: "income" | "expense";
}) {
  return (
    <Card>
      <CardBody>
        <p className="text-xs font-medium text-muted">{label}</p>
        <p className="financial mt-1.5 text-xl font-bold sm:text-2xl">{formatIDR(value)}</p>
        <p className={`mt-1.5 flex items-center gap-1 text-xs font-medium ${delta >= 0 ? (tone === "income" ? "text-income" : "text-expense") : "text-income"}`}>
          {delta >= 0 ? <ArrowUpRight className="size-3.5" aria-hidden /> : <ArrowDownRight className="size-3.5" aria-hidden />}
          {formatSignedIDR(delta)} <span className="font-normal text-muted">vs periode lalu</span>
        </p>
      </CardBody>
    </Card>
  );
}

/**
 * Desktop-only fund-flow widget (design's right rail): income in, expense out,
 * what stays. Every figure comes straight from the period summary; the
 * retention rate is net divided by income for the same period.
 */
function FundFlowCard({
  income,
  expense,
  net,
  periodLabel,
}: {
  income: number;
  expense: number;
  net: number;
  periodLabel: string;
}) {
  const retention = income > 0 ? (net / income) * 100 : null;

  return (
    <Card className="hidden xl:block">
      <CardHeader title="Aliran dana" description={periodLabel} />
      <CardBody>
        <ol className="space-y-1.5">
          <li className="flex items-center justify-between rounded-lg border border-line bg-surface-low px-3 py-2.5 text-sm">
            <span className="flex items-center gap-2">
              <span aria-hidden className="size-2.5 shrink-0 rounded-full bg-income" />
              <span className="font-medium">Pemasukan</span>
            </span>
            <span className="financial font-semibold text-income">{formatIDR(income)}</span>
          </li>
          <li aria-hidden className="flex justify-center text-xs text-muted-dim">
            ↓
          </li>
          <li className="flex items-center justify-between rounded-lg border border-line bg-surface-low px-3 py-2.5 text-sm">
            <span className="flex items-center gap-2">
              <span aria-hidden className="size-2.5 shrink-0 rounded-full bg-expense" />
              <span className="font-medium">Pengeluaran</span>
            </span>
            <span className="financial font-semibold text-expense">−{formatIDR(expense)}</span>
          </li>
          <li aria-hidden className="flex justify-center text-xs text-muted-dim">
            ↓
          </li>
          <li className="flex items-center justify-between rounded-lg border border-primary/25 bg-primary/5 px-3 py-2.5 text-sm">
            <span className="flex items-center gap-2">
              <span aria-hidden className="size-2.5 shrink-0 rounded-full bg-primary" />
              <span className="font-semibold">Alokasi bersih</span>
            </span>
            <span
              className={`financial font-bold ${net >= 0 ? "text-income" : "text-expense"}`}
            >
              {formatSignedIDR(net)}
            </span>
          </li>
        </ol>
        <p className="mt-3 text-xs text-muted">
          {retention !== null
            ? `Tingkat retensi kas: ${retention.toFixed(1)}% dari pemasukan periode ini.`
            : "Retensi kas tidak tersedia tanpa pemasukan pada periode ini."}
        </p>
      </CardBody>
    </Card>
  );
}

/**
 * Cash-flow chart as an area/line curve, mirroring the design-refs
 * "Trayektori Arus Kas" (solid income line + gradient area, dashed expense
 * line). Pure SVG with no library; hover columns carry native <title>
 * tooltips, and the visible legend/labels below stay as the text equivalent.
 * The svg scales uniformly via its viewBox (width:100%), so strokes and
 * labels never distort.
 */
function CashFlowChart({
  points,
}: {
  points: { label: string; income: number; expense: number }[];
}) {
  const visible = points.slice(-30);
  const max = Math.max(1, ...visible.map((point) => Math.max(point.income, point.expense)));
  const W = 640;
  const H = 200;
  const PAD_L = 46;
  const PAD_R = 8;
  const TOP = 12;
  const BASE = 186;
  const n = visible.length;
  const span = W - PAD_L - PAD_R;
  const x = (i: number) => (n <= 1 ? PAD_L + span / 2 : PAD_L + (i / (n - 1)) * span);
  const y = (value: number) => BASE - (value / max) * (BASE - TOP);
  const step = n <= 1 ? span : span / (n - 1);
  const line = (key: "income" | "expense") =>
    visible.map((point, i) => `${i === 0 ? "M" : "L"} ${x(i).toFixed(1)} ${y(point[key]).toFixed(1)}`).join(" ");
  const area = (key: "income" | "expense") =>
    n === 0 ? "" : `${line(key)} L ${x(n - 1).toFixed(1)} ${BASE} L ${x(0).toFixed(1)} ${BASE} Z`;

  return (
    <div>
      <svg viewBox={`0 0 ${W} ${H}`} className="w-full" role="img">
        <title>Arus kas harian: pemasukan versus pengeluaran</title>
        <defs>
          <linearGradient id="cashIncomeArea" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" style={{ stopColor: "var(--color-income)", stopOpacity: 0.35 }} />
            <stop offset="100%" style={{ stopColor: "var(--color-income)", stopOpacity: 0 }} />
          </linearGradient>
          <linearGradient id="cashExpenseArea" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" style={{ stopColor: "var(--color-expense)", stopOpacity: 0.28 }} />
            <stop offset="100%" style={{ stopColor: "var(--color-expense)", stopOpacity: 0 }} />
          </linearGradient>
        </defs>

        {[1, 0.5, 0].map((fraction) => (
          <g key={fraction}>
            <line
              x1={PAD_L}
              x2={W - PAD_R}
              y1={y(max * fraction)}
              y2={y(max * fraction)}
              stroke="rgba(255, 255, 255, 0.06)"
              strokeDasharray={fraction === 0 ? undefined : "4 4"}
            />
            <text x={PAD_L - 6} y={y(max * fraction) + 3.5} textAnchor="end" className="fill-muted text-[10px]">
              {fraction === 0 ? "0" : formatCompact(max * fraction)}
            </text>
          </g>
        ))}

        <path d={area("income")} fill="url(#cashIncomeArea)" />
        <path d={area("expense")} fill="url(#cashExpenseArea)" />
        <path
          d={line("income")}
          fill="none"
          stroke="var(--color-income)"
          strokeWidth="2.5"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <path
          d={line("expense")}
          fill="none"
          stroke="var(--color-expense)"
          strokeWidth="2"
          strokeDasharray="6 4"
          strokeLinecap="round"
          strokeLinejoin="round"
        />

        {visible.map((point, i) => (
          <rect
            key={`${point.label}-${i}`}
            aria-hidden
            x={x(i) - step / 2}
            y={TOP}
            width={step}
            height={BASE - TOP}
            fill="transparent"
          >
            <title>{`${point.label}: masuk ${formatIDR(point.income)}, keluar ${formatIDR(point.expense)}`}</title>
          </rect>
        ))}
      </svg>
      <div className="mt-2 flex items-center justify-between text-[11px] text-muted">
        <span>{visible[0]?.label}</span>
        <span className="flex items-center gap-3">
          <span className="flex items-center gap-1"><span className="size-2 rounded-sm bg-income" /> Masuk</span>
          <span className="flex items-center gap-1"><span className="size-2 rounded-sm bg-expense" /> Keluar</span>
        </span>
        <span>{visible[visible.length - 1]?.label}</span>
      </div>
      <p className="mt-1 text-right text-[11px] text-muted">Skala maksimum {formatIDR(max)}</p>
    </div>
  );
}
