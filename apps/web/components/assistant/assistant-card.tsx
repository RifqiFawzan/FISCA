"use client";

import { useState } from "react";
import Link from "next/link";
import { Check, Trash2 } from "lucide-react";

import { api } from "@/lib/api";
import type { AssistantCard, Invoice, Warning } from "@/lib/api";
import {
  formatDayMonthYear,
  formatIDR,
  formatMonthLabel,
  formatSignedIDR,
} from "@/lib/format";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import {
  Badge,
  Progress,
  statusForPercent,
  toneForPercent,
} from "@/components/ui/progress";
import { Alert } from "@/components/ui/feedback";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/confirm-dialog";
import { useAction } from "@/lib/use-api";
import { TransactionList } from "@/components/finance/transaction-row";

/** Renders the assistant card contract (plan.md §7.3). */
export function AssistantCardView({
  card,
  onApproved,
}: {
  card: AssistantCard;
  onApproved?: () => void;
}) {
  const approve = useAction();
  const remove = useAction();
  const correct = useAction();
  const [payingId, setPayingId] = useState<string | null>(null);
  const [paidIds, setPaidIds] = useState<Record<string, string>>({});
  const [payError, setPayError] = useState<string | null>(null);
  const [confirmDeleteOpen, setConfirmDeleteOpen] = useState(false);
  const trend = card.trend ?? [];

  async function settleInvoice(inv: Invoice) {
    setPayingId(inv.id);
    setPayError(null);
    try {
      const res = await api.invoices.pay(inv.id, { version: inv.version });
      const warn =
        res.warnings.length > 0
          ? " " + res.warnings.map((w) => w.message).join(" ")
          : "";
      setPaidIds((prev) => ({
        ...prev,
        [inv.id]: `Lunas dicatat.${warn}`,
      }));
      onApproved?.();
    } catch (err) {
      setPayError(err instanceof Error ? err.message : "Gagal melunasi invoice.");
    } finally {
      setPayingId(null);
    }
  }

  async function approveProposal() {
    if (!card.proposal) return;
    // Argumen kedua wajib: tanpa pesan, useAction tidak mengisi `success`
    // dan alert persetujuan di bawah tidak pernah tampil.
    const result = await approve.run(
      () => api.proposals.approve(card.proposal!.id, card.proposal!.baseVersion),
      "Usulan disetujui dan sudah berlaku.",
    );
    if (result) onApproved?.();
  }

  // Penghapusan = void (soft delete) lewat endpoint yang sama dengan halaman
  // Riwayat; kartu di server tidak diubah, jadi status sukses cukup tinggal
  // di komponen ini. Tanpa konfirmasi tombol ini, tidak ada baris yang berubah.
  // Argumen kedua run() wajib: tanpa pesan, useAction tidak pernah mengisi
  // `success` dan status sukses tak pernah tampil.
  async function removeTransaction(): Promise<boolean> {
    if (!card.transaction) return false;
    const res = await remove.run(
      () => api.transactions.void(card.transaction!.id, "Dihapus lewat asisten"),
      "Transaksi dibatalkan.",
    );
    return Boolean(res);
  }

  // Koreksi juga menunggu tombol ini: backend hanya menyiapkan kartu, jadi
  // baris baru berubah setelah PATCH dengan versi yang terlihat di kartu.
  async function applyCorrection() {
    if (!card.transaction || !card.proposed) return;
    await correct.run(
      () =>
        api.transactions.update(card.transaction!.id, {
          version: card.transaction!.version,
          ...card.proposed,
        }),
      "Transaksi dikoreksi.",
    );
  }

  return (
    <Card className="mt-2 overflow-hidden border-ai/20">
      <CardHeader
        title={card.title || "Hasil"}
        description={card.type.replace(/_/g, " ")}
        action={
          <Badge tone={card.type === "error" ? "danger" : "ai"}>
            {card.type === "transaction_result" ? "Tercatat" : "Asisten"}
          </Badge>
        }
      />
      <CardBody className="space-y-3 pt-3">
        {card.body ? <p className="text-sm leading-6 text-muted">{card.body}</p> : null}

        {card.transaction ? (
          <div className="rounded-lg border border-line bg-surface-low px-3.5 py-3">
            <div className="flex items-baseline justify-between gap-3">
              <span className="min-w-0 truncate text-sm font-semibold">{card.transaction.description}</span>
              <span className="financial shrink-0 text-sm font-bold">{formatIDR(card.transaction.amount)}</span>
            </div>
            <p className="mt-1 text-xs text-muted">
              {card.transaction.categoryName ?? "Tanpa kategori"} · {card.transaction.accountName ?? "Akun utama"}
            </p>
          </div>
        ) : null}

        {card.summary ? (
          <div className="grid grid-cols-3 gap-2">
            <SummaryTile label="Masuk" value={card.summary.income} tone="text-income" />
            <SummaryTile label="Keluar" value={card.summary.expense} tone="text-expense" />
            <SummaryTile
              label="Bersih"
              value={card.summary.net}
              tone={card.summary.net >= 0 ? "text-income" : "text-expense"}
            />
          </div>
        ) : null}

        {/* Saldo per akun (kartu account_balance): angka dari ledger backend;
            saldo negatif memakai warna expense supaya defisit langsung terbaca. */}
        {card.accounts && card.accounts.length > 0 ? (
          <ul className="space-y-1.5">
            {card.accounts.map((account) => (
              <li
                key={account.id}
                className="flex items-baseline justify-between gap-3 rounded-lg border border-line bg-surface-low px-3 py-2"
              >
                <span className="min-w-0 truncate text-sm">
                  {account.name}
                  {account.isDefault ? (
                    <span className="ml-1.5 text-[11px] text-muted">utama</span>
                  ) : null}
                </span>
                <span
                  className={`financial shrink-0 text-sm font-semibold ${
                    account.balance >= 0 ? "text-income" : "text-expense"
                  }`}
                >
                  {formatIDR(account.balance)}
                </span>
              </li>
            ))}
          </ul>
        ) : null}

        {/* Chart tren mini dari monthlyTrend backend (angka dihitung server;
            legend + label bulan + teks KPI di atas adalah padanan teksnya). */}
        {trend.length > 0 ? (
          <div className="rounded-lg border border-line bg-surface-low p-3">
            <div className="mb-2 flex items-center justify-between gap-2">
              {/* Sentence case, bukan uppercase: judul saudara di kartu juga
                  sentence case, dan DESIGN.md §4.2 melarang micro-label
                  uppercase untuk frasa Indonesia yang panjang. */}
              <p className="text-xs font-semibold text-muted">
                Tren masuk vs keluar
              </p>
              <span className="flex items-center gap-3 text-[11px] text-muted">
                <span className="flex items-center gap-1">
                  <span aria-hidden className="size-2 rounded-sm bg-income" /> Masuk
                </span>
                <span className="flex items-center gap-1">
                  <span aria-hidden className="size-2 rounded-sm bg-expense" /> Keluar
                </span>
              </span>
            </div>
            <div
              role="img"
              aria-label={`Grafik batang pemasukan dan pengeluaran ${Math.min(12, trend.length)} periode terakhir`}
              className="flex h-20 items-end justify-between gap-1"
            >
              {trend.slice(-12).map((point) => {
                const max = Math.max(
                  1,
                  ...trend.map((x) => Math.max(x.income, x.expense)),
                );
                return (
                  <div
                    key={point.month}
                    title={`${formatMonthLabel(point.month)}: masuk ${formatIDR(point.income)}, keluar ${formatIDR(point.expense)}`}
                    className="flex h-full min-w-0 flex-1 items-end justify-center gap-px"
                  >
                    <span
                      aria-hidden
                      className="w-1/2 rounded-t-sm bg-income/80"
                      style={{ height: `${Math.max(4, (point.income / max) * 100)}%` }}
                    />
                    <span
                      aria-hidden
                      className="w-1/2 rounded-t-sm bg-expense/80"
                      style={{ height: `${Math.max(4, (point.expense / max) * 100)}%` }}
                    />
                  </div>
                );
              })}
            </div>
            <div className="mt-1.5 flex justify-between text-[10px] text-muted">
              <span>{formatMonthLabel(trend[0].month)}</span>
              <span>{formatMonthLabel(trend[trend.length - 1].month)}</span>
            </div>
          </div>
        ) : null}

        {card.period ? (
          <p className="text-xs text-muted">Periode: {card.period.label}</p>
        ) : null}

        {card.categories && card.categories.length > 0 && card.type !== "budget_status" ? (
          <>
            {/* Bar bertumpuk dekoratif; setiap nilai diulang di daftar di
                bawahnya supaya pembaca layar tetap mendapat angkanya. */}
            <div
              aria-hidden
              className="flex h-2 w-full overflow-hidden rounded-full bg-surface-high"
            >
              {card.categories.slice(0, 5).map((category) => (
                <span
                  key={`bar-${category.categoryId ?? category.name}`}
                  className="h-full transition-[width] duration-300"
                  style={{
                    backgroundColor: category.color || "#4EDEA3",
                    width: `${Math.min(1, Math.max(0, category.percent)) * 100}%`,
                  }}
                />
              ))}
            </div>
            <ul className="space-y-2">
              {card.categories.slice(0, 5).map((category) => (
                <li key={category.categoryId ?? category.name}>
                  <div className="mb-1 flex justify-between gap-2 text-xs">
                    <span className="truncate">{category.name}</span>
                    <span className="financial font-semibold">{formatIDR(category.total)}</span>
                  </div>
                  <Progress value={Math.min(1, category.percent)} className="h-1.5" />
                </li>
              ))}
            </ul>
          </>
        ) : null}

        {card.comparison ? (
          <div className="space-y-2.5">
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <SummaryTile
                label={card.comparison.previousPeriod.label}
                value={card.comparison.previous.expense}
                tone="text-muted"
              />
              <SummaryTile
                label={card.comparison.period.label}
                value={card.comparison.current.expense}
                tone="text-foreground"
              />
              <div className="rounded-lg border border-line bg-surface-low px-2.5 py-2">
                <p className="text-[11px] text-muted">Selisih</p>
                <p
                  className={`financial mt-0.5 truncate text-xs font-semibold sm:text-sm ${
                    card.comparison.delta.expense > 0
                      ? "text-expense"
                      : card.comparison.delta.expense < 0
                        ? "text-income"
                        : "text-muted"
                  }`}
                >
                  {formatSignedIDR(card.comparison.delta.expense)}
                </p>
              </div>
            </div>
            {card.comparison.categories.length > 0 ? (
              <ul className="space-y-1.5">
                {[...card.comparison.categories]
                  .sort((a, b) => b.delta - a.delta)
                  .slice(0, 5)
                  .map((cat) => (
                    <li
                      key={cat.categoryId ?? cat.name}
                      className="flex items-center justify-between gap-2 rounded-lg border border-line bg-surface-low px-3 py-2 text-xs"
                    >
                      <span className="min-w-0 truncate">{cat.name}</span>
                      <span
                        className={`financial shrink-0 font-semibold ${
                          cat.delta > 0
                            ? "text-expense"
                            : cat.delta < 0
                              ? "text-income"
                              : "text-muted"
                        }`}
                      >
                        {formatSignedIDR(cat.delta)}
                      </span>
                    </li>
                  ))}
              </ul>
            ) : null}
          </div>
        ) : null}

        {card.invoices ? (
          <div className="space-y-2">
            {payError ? <Alert tone="error">{payError}</Alert> : null}
            {card.invoices.length === 0 ? (
              <p className="text-sm text-muted">Tidak ada invoice yang belum dibayar.</p>
            ) : (
              <ul className="space-y-2">
                {card.invoices.slice(0, 6).map((inv) => {
                  const settledNote = paidIds[inv.id];
                  const isPayable = inv.direction === "payable";
                  const dueTone = inv.isOverdue
                    ? "danger"
                    : inv.daysUntilDue <= 3
                      ? "warning"
                      : "primary";
                  const dueLabel = inv.isOverdue
                    ? `Lewat ${Math.abs(inv.daysUntilDue)} hari`
                    : inv.daysUntilDue === 0
                      ? "Hari ini"
                      : formatDayMonthYear(`${inv.dueDate}T00:00:00`);
                  return (
                    <li
                      key={inv.id}
                      className="rounded-lg border border-line bg-surface-low px-3 py-2.5"
                    >
                      <div className="flex flex-wrap items-start justify-between gap-2">
                        <div className="min-w-0">
                          <p className="truncate text-sm font-semibold">
                            {inv.counterparty}
                          </p>
                          <p className="truncate text-xs text-muted">
                            {inv.description} · {isPayable ? "Tagihan" : "Piutang"}
                          </p>
                        </div>
                        <div className="text-right">
                          <p className="financial text-sm font-bold">
                            {formatIDR(inv.amount)}
                          </p>
                          <Badge tone={settledNote ? "income" : dueTone}>
                            {settledNote ? "Lunas" : dueLabel}
                          </Badge>
                        </div>
                      </div>
                      {settledNote ? (
                        <p className="mt-2 text-xs text-income">{settledNote}</p>
                      ) : (
                        <div className="mt-2">
                          <Button
                            size="sm"
                            variant="secondary"
                            icon={<Check className="size-3.5" aria-hidden />}
                            loading={payingId === inv.id}
                            onClick={() => settleInvoice(inv)}
                          >
                            Tandai lunas
                          </Button>
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        ) : null}

        {card.forecast ? (
          <div className="space-y-2 text-xs text-muted">
            <div className="rounded-lg border border-line bg-surface-low px-3 py-2.5 space-y-1">
              <p>
                Rata-rata historis ({card.forecast.monthsAnalyzed} bulan): masuk{" "}
                <span className="financial font-semibold text-income">
                  {formatIDR(card.forecast.baselineIncome)}
                </span>
                , keluar{" "}
                <span className="financial font-semibold text-expense">
                  {formatIDR(card.forecast.baselineExpense)}
                </span>
                .
              </p>
              {(card.forecast.scheduledPayables > 0 || card.forecast.scheduledReceivables > 0) ? (
                <p>
                  Invoice jatuh tempo: tagihan{" "}
                  <span className="financial font-semibold text-foreground">
                    {formatIDR(card.forecast.scheduledPayables)}
                  </span>
                  , piutang{" "}
                  <span className="financial font-semibold text-income">
                    {formatIDR(card.forecast.scheduledReceivables)}
                  </span>
                  .
                </p>
              ) : null}
            </div>
            {card.forecast.limitations.length > 0 ? (
              <Alert tone={card.forecast.sufficientData ? "info" : "warning"}>
                {card.forecast.limitations[0]}
              </Alert>
            ) : null}
          </div>
        ) : null}

        {card.budget ? (
          <div className="space-y-3">
            <div className="space-y-2">
              <div className="flex justify-between gap-2 text-sm">
                <span className="font-semibold">{formatIDR(card.budget.spent)} terpakai</span>
                <span className="text-muted">dari {formatIDR(card.budget.overallLimit)}</span>
              </div>
              <Progress value={card.budget.percent} tone={toneForPercent(card.budget.percent)} />
              <p className="text-xs text-muted">
                {card.budget.remaining < 0
                  ? `Melebihi batas ${formatIDR(-card.budget.remaining)}`
                  : `Sisa ${formatIDR(card.budget.remaining)}`}
              </p>
            </div>
            {card.budget.categories.length > 0 ? (
              <ul className="space-y-2 border-t border-line pt-2.5">
                {card.budget.categories.map((cat) => {
                  const status = statusForPercent(cat.percent);
                  return (
                    <li key={cat.categoryId} className="space-y-1">
                      <div className="flex items-center justify-between gap-2 text-xs">
                        <span className="min-w-0 truncate font-medium">{cat.name}</span>
                        <span className="flex shrink-0 items-center gap-1.5">
                          <span className="financial text-muted">
                            {formatIDR(cat.spent)} / {formatIDR(cat.limit)}
                          </span>
                          <Badge tone={status.tone}>{status.label}</Badge>
                        </span>
                      </div>
                      <Progress
                        value={cat.percent}
                        tone={toneForPercent(cat.percent)}
                        className="h-1.5"
                      />
                      {cat.spent > cat.limit ? (
                        <p className="financial text-[11px] text-danger">
                          Melebihi batas {formatIDR(cat.spent - cat.limit)}
                        </p>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            ) : null}
            {card.type === "budget_status" && card.categories && card.categories.length > 0 ? (
              <div className="border-t border-line pt-2.5">
                <p className="mb-1.5 text-xs font-semibold text-muted">
                  Di luar alokasi kategori
                </p>
                <ul className="space-y-1">
                  {card.categories.slice(0, 5).map((cat) => (
                    <li
                      key={cat.categoryId ?? cat.name}
                      className="flex justify-between gap-2 text-xs"
                    >
                      <span className="truncate">{cat.name}</span>
                      <span className="financial shrink-0 font-semibold text-warning">
                        {formatIDR(cat.total)}
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
          </div>
        ) : null}

        {card.items && card.items.length > 0 ? (
          <div className="-mx-4 border-t border-line sm:-mx-5">
            <TransactionList items={card.items.slice(0, 8)} />
          </div>
        ) : null}

        {card.proposal ? (
          <div className="space-y-2">
            <Alert tone="info">
              Perubahan budget belum berlaku. Setujui terlebih dahulu untuk menerapkannya.
            </Alert>
            {approve.error ? <Alert tone="error">{approve.error}</Alert> : null}
            {approve.success ? <Alert tone="success">{approve.success}</Alert> : null}
            <Button
              size="sm"
              icon={<Check className="size-3.5" aria-hidden />}
              loading={approve.pending}
              disabled={Boolean(approve.success)}
              onClick={approveProposal}
            >
              Setujui usulan
            </Button>
          </div>
        ) : null}

        {/* Konfirmasi hapus: satu-satunya jalan baris berubah adalah tekan
            tombol ini (void = soft delete, masih terlihat di Riwayat). */}
        {card.type === "delete_confirmation" && card.transaction ? (
          <div className="space-y-2">
            {remove.error ? <Alert tone="error">{remove.error}</Alert> : null}
            {remove.success ? (
              <Alert tone="success">
                {remove.success} Baris ini tetap terlihat di halaman Riwayat dengan status dibatalkan.
              </Alert>
            ) : null}
            <Button
              variant="danger"
              size="sm"
              icon={<Trash2 className="size-3.5" aria-hidden />}
              loading={remove.pending}
              disabled={Boolean(remove.success)}
              onClick={() => setConfirmDeleteOpen(true)}
            >
              Hapus transaksi
            </Button>
            <ConfirmDialog
              open={confirmDeleteOpen}
              onClose={() => {
                if (!remove.pending) setConfirmDeleteOpen(false);
              }}
              onConfirm={async () => {
                const ok = await removeTransaction();
                if (ok) setConfirmDeleteOpen(false);
              }}
              pending={remove.pending}
              error={remove.error}
              title="Batalkan transaksi ini?"
              description="Status transaksi akan diubah menjadi dibatalkan dan saldo akun otomatis disesuaikan. Baris tetap tercatat di riwayat audit."
              itemName={card.transaction.description}
              itemMeta={formatIDR(card.transaction.amount)}
              confirmLabel="Ya, batalkan transaksi"
            />
          </div>
        ) : null}

        {/* Konfirmasi koreksi: nominal/deskripsi baru baru dikirim setelah
            tombol ini ditekan, memakai versi transaksi yang tampil di kartu. */}
        {card.type === "correction_confirmation" && card.transaction && card.proposed ? (
          <div className="space-y-2">
            {correct.error ? <Alert tone="error">{correct.error}</Alert> : null}
            {correct.success ? <Alert tone="success">{correct.success}</Alert> : null}
            <Button
              size="sm"
              icon={<Check className="size-3.5" aria-hidden />}
              loading={correct.pending}
              disabled={Boolean(correct.success)}
              onClick={applyCorrection}
            >
              Terapkan koreksi
            </Button>
          </div>
        ) : null}

        {card.unusual ? (
          <div className="space-y-2">
            {card.unusual.sufficientData ? (
              card.unusual.findings.length > 0 ? (
                card.unusual.findings.map((finding) => (
                  <Alert key={finding.categoryName} tone="warning">
                    {finding.message}
                  </Alert>
                ))
              ) : (
                <p className="text-sm text-muted">Tidak ada anomali pada periode ini.</p>
              )
            ) : (
              <Alert tone="info">{card.unusual.limitations.join(" ") || "Data belum cukup untuk analisis."}</Alert>
            )}
          </div>
        ) : null}

        {card.warnings && card.warnings.length > 0 ? (
          <div className="space-y-1.5">
            {card.warnings.map((warning: Warning, index) => (
              <Alert key={`${warning.type}-${index}`} tone="warning">
                {warning.message}
              </Alert>
            ))}
          </div>
        ) : null}

        {/* CTA ke halaman nyata (bukan tombol mati): kartu analisis
            mengarah ke laporan penuh, kartu budget ke halaman budget. */}
        {card.type === "financial_summary" ||
        card.type === "spending_comparison" ||
        card.type === "cash_flow_forecast" ? (
          <Link
            href="/reports"
            className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
          >
            Lihat laporan lengkap
          </Link>
        ) : card.type === "budget_status" && card.budget ? (
          <Link
            href="/budget"
            className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
          >
            Kelola budget
          </Link>
        ) : card.type === "invoice_list" ? (
          <Link
            href="/invoices"
            className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
          >
            Kelola invoice
          </Link>
        ) : null}

        {card.missingFields && card.missingFields.length > 0 ? (
          <p className="text-xs text-muted">
            Informasi yang dibutuhkan: {card.missingFields.join(", ")}. Balas pesan ini untuk melengkapi.
          </p>
        ) : null}
      </CardBody>
    </Card>
  );
}

function SummaryTile({
  label,
  value,
  tone,
}: {
  label: string;
  value: number;
  tone: string;
}) {
  return (
    <div className="rounded-lg border border-line bg-surface-low px-2.5 py-2">
      <p className="text-[11px] text-muted">{label}</p>
      <p className={`financial mt-0.5 truncate text-xs font-semibold sm:text-sm ${tone}`}>
        {formatIDR(value)}
      </p>
    </div>
  );
}
