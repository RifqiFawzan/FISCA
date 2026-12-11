"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import {
  ArrowDownLeft,
  ArrowUpRight,
  CalendarClock,
  Check,
  FileText,
  Plus,
} from "lucide-react";

import {
  api,
  errorMessage,
  useHasToken,
  type Account,
  type Category,
  type Invoice,
  type InvoiceDirection,
} from "@/lib/api";
import { useAction, useApi } from "@/lib/use-api";
import { useIsDesktop } from "@/lib/use-desktop";
import {
  formatDateInput,
  formatDayMonthYear,
  formatIDR,
  parseAmountInput,
} from "@/lib/format";
import { PageHeader } from "@/components/ui/page-header";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Alert, RetryButton, Skeleton } from "@/components/ui/feedback";
import { Field, Input, Select, Textarea } from "@/components/ui/field";
import { Badge } from "@/components/ui/progress";
import { Segmented } from "@/components/ui/segmented";
import { EmptyState } from "@/components/ui/empty-state";
import { Sheet } from "@/components/ui/sheet";
import { ConfirmDialog } from "@/components/ui/confirm-dialog";

type StatusFilter = "all" | "unpaid" | "overdue" | "paid";
type DirectionFilter = "all" | "payable" | "receivable";

const STATUS_FILTERS = [
  { value: "all", label: "Semua" },
  { value: "unpaid", label: "Belum bayar" },
  { value: "overdue", label: "Lewat tempo" },
  { value: "paid", label: "Lunas" },
] as const;

const DIRECTION_FILTERS = [
  { value: "all", label: "Semua jenis" },
  { value: "payable", label: "Tagihan bayar" },
  { value: "receivable", label: "Piutang klien" },
] as const;

function localDateOffset(daysFromNow: number): string {
  const date = new Date();
  date.setDate(date.getDate() + daysFromNow);
  return formatDateInput(date.toISOString());
}

function invoiceStatusMeta(inv: Invoice): {
  label: string;
  tone: "primary" | "warning" | "danger" | "income" | "neutral";
} {
  if (inv.status === "paid") return { label: "Lunas", tone: "income" };
  if (inv.status === "cancelled") return { label: "Dibatalkan", tone: "neutral" };
  if (inv.isOverdue) {
    return { label: `Lewat ${Math.abs(inv.daysUntilDue)} hari`, tone: "danger" };
  }
  if (inv.daysUntilDue === 0) return { label: "Jatuh tempo hari ini", tone: "warning" };
  if (inv.daysUntilDue <= 3) return { label: `${inv.daysUntilDue} hari lagi`, tone: "warning" };
  return { label: "Belum dibayar", tone: "primary" };
}

function directionLabel(direction: InvoiceDirection): string {
  return direction === "receivable" ? "Piutang klien" : "Tagihan bayar";
}

export function InvoicesView() {
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("unpaid");
  const [directionFilter, setDirectionFilter] = useState<DirectionFilter>("all");
  const [searchQuery, setSearchQuery] = useState("");
  const [sheetOpen, setSheetOpen] = useState(false);
  const [editing, setEditing] = useState<Invoice | null>(null);
  const [paying, setPaying] = useState<Invoice | null>(null);
  const [archiving, setArchiving] = useState<Invoice | null>(null);
  const [archivePending, setArchivePending] = useState(false);
  const [archiveError, setArchiveError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const isDesktop = useIsDesktop(1280);
  const invoices = useApi(() => api.invoices.list({ limit: 100 }), "invoices:all");
  const accounts = useApi(() => api.accounts.list(), "accounts");
  const categories = useApi(() => api.categories.list(), "categories");

  const authed = useHasToken();

  const allItems = useMemo(() => invoices.data ?? [], [invoices.data]);

  const summary = useMemo(() => {
    let payableUnpaid = 0;
    let receivableUnpaid = 0;
    let overdueCount = 0;
    let unpaidCount = 0;
    for (const inv of allItems) {
      if (inv.status !== "unpaid") continue;
      unpaidCount++;
      if (inv.direction === "payable") payableUnpaid += inv.amount;
      else receivableUnpaid += inv.amount;
      if (inv.isOverdue) overdueCount++;
    }
    return { payableUnpaid, receivableUnpaid, overdueCount, unpaidCount };
  }, [allItems]);

  const filtered = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return allItems.filter((inv) => {
      if (statusFilter === "overdue") {
        if (!inv.isOverdue) return false;
      } else if (statusFilter !== "all" && inv.status !== statusFilter) {
        return false;
      }
      if (directionFilter !== "all" && inv.direction !== directionFilter) {
        return false;
      }
      if (q) {
        const hay = `${inv.counterparty} ${inv.description} ${inv.invoiceNumber ?? ""}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [allItems, statusFilter, directionFilter, searchQuery]);

  if (!authed) {
    return (
      <div className="space-y-6">
        <PageHeader title="Tagihan & Invoice" />
        <Alert tone="warning" title="Belum ada token akses">
          <Link href="/login" className="underline">
            Masuk
          </Link>{" "}
          untuk melanjutkan.
        </Alert>
      </div>
    );
  }

  function openCreate() {
    setEditing(null);
    setSheetOpen(true);
  }

  function openEdit(inv: Invoice) {
    setEditing(inv);
    setSheetOpen(true);
  }

  async function confirmArchiveInvoice() {
    if (!archiving) return;
    setArchivePending(true);
    setArchiveError(null);
    try {
      await api.invoices.archive(archiving.id);
      setNotice(`Invoice "${archiving.description}" diarsipkan.`);
      setArchiving(null);
      invoices.reload();
    } catch (err) {
      setArchiveError(errorMessage(err));
    } finally {
      setArchivePending(false);
    }
  }

  const hasActiveFilters =
    statusFilter !== "all" || directionFilter !== "all" || searchQuery.trim() !== "";

  return (
    <div className="space-y-5">
      <PageHeader
        title="Tagihan & Invoice"
        description="Catat tagihan yang harus dibayar dan invoice ke klien. Pelunasan otomatis mencatat transaksi ke akun pilihan."
        action={
          <Button icon={<Plus className="size-4" aria-hidden />} onClick={openCreate}>
            Invoice baru
          </Button>
        }
      />
      <Link href="/subscriptions" className="inline-flex min-h-11 items-center text-sm font-semibold text-primary underline underline-offset-4">Kelola langganan AI dan layanan lainnya</Link>

      {notice ? <Alert tone="success">{notice}</Alert> : null}

      {invoices.data ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <SummaryStat
            label="Tagihan harus dibayar"
            value={formatIDR(summary.payableUnpaid)}
            meta="Kewajiban belum lunas"
            tone="expense"
          />
          <SummaryStat
            label="Piutang dari klien"
            value={formatIDR(summary.receivableUnpaid)}
            meta="Menunggu pembayaran masuk"
            tone="income"
          />
          <SummaryStat
            label="Belum dibayar"
            value={`${summary.unpaidCount} invoice`}
            meta={
              summary.overdueCount > 0
                ? `${summary.overdueCount} sudah lewat jatuh tempo`
                : "Tidak ada yang lewat jatuh tempo"
            }
            tone={summary.overdueCount > 0 ? "warning" : "neutral"}
          />
        </div>
      ) : null}

      <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
        <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center">
          <Segmented
            value={statusFilter}
            options={STATUS_FILTERS}
            onChange={(v) => setStatusFilter(v as StatusFilter)}
            size="sm"
          />
          <Segmented
            value={directionFilter}
            options={DIRECTION_FILTERS}
            onChange={(v) => setDirectionFilter(v as DirectionFilter)}
            size="sm"
          />
        </div>
        <div className="w-full lg:w-72">
          <label htmlFor="invoice-search" className="sr-only">
            Cari vendor, klien, atau nomor invoice
          </label>
          <Input
            id="invoice-search"
            type="search"
            placeholder="Cari pihak, deskripsi, nomor..."
            value={searchQuery}
            onChange={(event) => setSearchQuery(event.target.value)}
          />
        </div>
      </div>

      {invoices.loading && !invoices.data ? (
        <div className="space-y-4">
          <Skeleton className="h-28" />
          <Skeleton className="h-44" />
        </div>
      ) : invoices.error && !invoices.data ? (
        <Alert
          tone="error"
          title="Daftar invoice gagal dimuat"
          action={<RetryButton onClick={invoices.reload} />}
        >
          {invoices.error}
        </Alert>
      ) : allItems.length === 0 ? (
        <EmptyState
          icon={FileText}
          title="Belum ada tagihan atau invoice"
          description="Simpan tagihan yang harus dibayar atau invoice ke klien agar Asisten bisa menjawab tagihan yang belum lunas dan memasukkannya ke estimasi cash flow."
          action={
            <Button onClick={openCreate} icon={<Plus className="size-4" aria-hidden />}>
              Buat invoice pertama
            </Button>
          }
        />
      ) : filtered.length === 0 ? (
        <Card>
          <CardBody className="flex flex-col items-start gap-3 py-6 sm:flex-row sm:items-center sm:justify-between">
            <p className="text-sm text-muted">
              Tidak ada invoice yang cocok dengan filter ini.
            </p>
            {hasActiveFilters ? (
              <Button
                variant="secondary"
                size="sm"
                onClick={() => {
                  setStatusFilter("all");
                  setDirectionFilter("all");
                  setSearchQuery("");
                }}
              >
                Tampilkan semua
              </Button>
            ) : null}
          </CardBody>
        </Card>
      ) : isDesktop ? (
        <Card>
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left">
              <thead>
                <tr className="border-b border-line text-xs uppercase tracking-wider text-muted">
                  <th className="px-4 py-3 font-semibold">Pihak &amp; deskripsi</th>
                  <th className="px-4 py-3 font-semibold">Jenis</th>
                  <th className="px-4 py-3 font-semibold">Jatuh tempo</th>
                  <th className="px-4 py-3 font-semibold">Status</th>
                  <th className="px-4 py-3 text-right font-semibold">Nominal</th>
                  <th className="px-4 py-3 text-right font-semibold">Aksi</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {filtered.map((inv) => {
                  const status = invoiceStatusMeta(inv);
                  const isPayable = inv.direction === "payable";
                  return (
                    <tr key={inv.id} className="hover:bg-surface-high/30">
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-3">
                          <span
                            aria-hidden
                            className={`grid size-9 shrink-0 place-items-center rounded-lg ${
                              isPayable ? "bg-expense/10 text-expense" : "bg-income/10 text-income"
                            }`}
                          >
                            {isPayable ? (
                              <ArrowUpRight className="size-4" />
                            ) : (
                              <ArrowDownLeft className="size-4" />
                            )}
                          </span>
                          <div className="min-w-0">
                            <p className="truncate text-sm font-semibold text-foreground">
                              {inv.counterparty}
                            </p>
                            <p className="truncate text-xs text-muted">
                              {inv.description}
                              {inv.invoiceNumber ? ` · ${inv.invoiceNumber}` : ""}
                            </p>
                          </div>
                        </div>
                      </td>
                      <td className="whitespace-nowrap px-4 py-3 text-xs text-muted">
                        {directionLabel(inv.direction)}
                      </td>
                      <td className="whitespace-nowrap px-4 py-3 text-xs text-muted">
                        <span className="financial">{formatDayMonthYear(`${inv.dueDate}T00:00:00`)}</span>
                      </td>
                      <td className="whitespace-nowrap px-4 py-3">
                        <Badge tone={status.tone}>{status.label}</Badge>
                      </td>
                      <td
                        className={`financial whitespace-nowrap px-4 py-3 text-right text-sm font-bold ${
                          isPayable ? "text-foreground" : "text-income"
                        }`}
                      >
                        {formatIDR(inv.amount)}
                      </td>
                      <td className="whitespace-nowrap px-4 py-3 text-right">
                        <div className="inline-flex items-center justify-end gap-2">
                          {inv.status === "unpaid" ? (
                            <>
                              <Button
                                size="sm"
                                icon={<Check className="size-3.5" aria-hidden />}
                                onClick={() => setPaying(inv)}
                              >
                                Tandai lunas
                              </Button>
                              <Button size="sm" variant="secondary" onClick={() => openEdit(inv)}>
                                Ubah
                              </Button>
                            </>
                          ) : inv.paidAccountName ? (
                            <span className="text-xs text-muted">via {inv.paidAccountName}</span>
                          ) : null}
                          <Button
                            size="sm"
                            variant="ghost"
                            disabled={archivePending}
                            onClick={() => {
                              setArchiveError(null);
                              setArchiving(inv);
                            }}
                          >
                            Arsipkan
                          </Button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {filtered.map((inv) => {
            const status = invoiceStatusMeta(inv);
            const isPayable = inv.direction === "payable";
            return (
              <Card key={inv.id}>
                <CardHeader
                  title={inv.counterparty}
                  description={`${inv.description}${inv.invoiceNumber ? ` · ${inv.invoiceNumber}` : ""}`}
                  icon={
                    isPayable ? (
                      <ArrowUpRight className="size-5 text-expense" />
                    ) : (
                      <ArrowDownLeft className="size-5 text-income" />
                    )
                  }
                  iconClassName={isPayable ? "bg-expense/10 text-expense" : "bg-income/10 text-income"}
                  action={<Badge tone={status.tone}>{status.label}</Badge>}
                />
                <CardBody className="space-y-3">
                  <div className="flex items-baseline justify-between gap-3">
                    <span className="text-xs text-muted">{directionLabel(inv.direction)}</span>
                    <span
                      className={`financial text-lg font-bold ${
                        isPayable ? "text-foreground" : "text-income"
                      }`}
                    >
                      {formatIDR(inv.amount)}
                    </span>
                  </div>
                  <p className="flex items-center gap-1.5 text-xs text-muted">
                    <CalendarClock className="size-3.5 shrink-0" aria-hidden />
                    Jatuh tempo:{" "}
                    <span className="financial font-medium text-foreground">
                      {formatDayMonthYear(`${inv.dueDate}T00:00:00`)}
                    </span>
                  </p>
                  {inv.paidAt ? (
                    <p className="text-xs text-muted">
                      Dilunasi {formatDayMonthYear(inv.paidAt)}
                      {inv.paidAccountName ? ` via ${inv.paidAccountName}` : ""}
                    </p>
                  ) : null}
                  <div className="flex flex-wrap gap-2 pt-1">
                    {inv.status === "unpaid" ? (
                      <>
                        <Button
                          size="sm"
                          icon={<Check className="size-3.5" aria-hidden />}
                          onClick={() => setPaying(inv)}
                        >
                          Tandai lunas
                        </Button>
                        <Button size="sm" variant="secondary" onClick={() => openEdit(inv)}>
                          Ubah
                        </Button>
                      </>
                    ) : null}
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={archivePending}
                      onClick={() => {
                        setArchiveError(null);
                        setArchiving(inv);
                      }}
                    >
                      Arsipkan
                    </Button>
                  </div>
                </CardBody>
              </Card>
            );
          })}
        </div>
      )}

      {sheetOpen ? (
        <InvoiceSheet
          key={editing?.id ?? "new"}
          open
          onClose={() => setSheetOpen(false)}
          categories={categories.data ?? []}
          initial={editing}
          onSaved={(message) => {
            setSheetOpen(false);
            setNotice(message);
            invoices.reload();
          }}
        />
      ) : null}

      {paying ? (
        <PayInvoiceSheet
          key={paying.id}
          invoice={paying}
          accounts={accounts.data ?? []}
          categories={categories.data ?? []}
          onClose={() => setPaying(null)}
          onPaid={(message) => {
            setPaying(null);
            setNotice(message);
            invoices.reload();
            accounts.reload();
          }}
        />
      ) : null}

      <ConfirmDialog
        open={archiving !== null}
        onClose={() => setArchiving(null)}
        onConfirm={confirmArchiveInvoice}
        pending={archivePending}
        error={archiveError}
        title="Arsipkan invoice ini?"
        description="Invoice akan disembunyikan dari daftar aktif Tagihan & Invoice. Transaksi pelunasan yang sudah tercatat tidak ikut berubah."
        itemName={archiving ? `${archiving.counterparty} (${archiving.description})` : undefined}
        itemMeta={
          archiving
            ? `${directionLabel(archiving.direction)} · ${formatIDR(archiving.amount)}`
            : undefined
        }
        confirmLabel="Ya, arsipkan"
      />
    </div>
  );
}

function SummaryStat({
  label,
  value,
  meta,
  tone,
}: {
  label: string;
  value: string;
  meta: string;
  tone: "income" | "expense" | "warning" | "neutral";
}) {
  const valueTone =
    tone === "income"
      ? "text-income"
      : tone === "expense"
        ? "text-expense"
        : tone === "warning"
          ? "text-warning"
          : "text-foreground";
  return (
    <div className="rounded-xl border border-line bg-surface px-4 py-4">
      <p className="text-xs font-semibold text-muted">{label}</p>
      <p className={`financial mt-2 text-xl font-bold ${valueTone}`}>{value}</p>
      <p className="mt-1 text-xs text-muted">{meta}</p>
    </div>
  );
}

function InvoiceSheet({
  open,
  onClose,
  categories,
  initial,
  onSaved,
}: {
  open: boolean;
  onClose: () => void;
  categories: Category[];
  initial: Invoice | null;
  onSaved: (message: string) => void;
}) {
  const action = useAction();
  const isEdit = initial !== null;
  const [direction, setDirection] = useState<InvoiceDirection>(initial?.direction ?? "payable");
  const [counterparty, setCounterparty] = useState(initial?.counterparty ?? "");
  const [description, setDescription] = useState(initial?.description ?? "");
  const [amountRaw, setAmountRaw] = useState(initial ? String(initial.amount) : "");
  const [invoiceNumber, setInvoiceNumber] = useState(initial?.invoiceNumber ?? "");
  const [issueDate, setIssueDate] = useState(initial?.issueDate ?? localDateOffset(0));
  const [dueDate, setDueDate] = useState(initial?.dueDate ?? localDateOffset(7));
  const [categoryId, setCategoryId] = useState(initial?.categoryId ?? "");
  const [notes, setNotes] = useState(initial?.notes ?? "");
  const [localError, setLocalError] = useState<string | null>(null);

  const expectedKind = direction === "receivable" ? "income" : "expense";
  const matchingCategories = categories.filter((c) => c.kind === expectedKind);

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setLocalError(null);

    if (!counterparty.trim()) {
      setLocalError("Nama vendor atau klien wajib diisi.");
      return;
    }
    if (!description.trim()) {
      setLocalError("Deskripsi tagihan atau invoice wajib diisi.");
      return;
    }
    const amount = parseAmountInput(amountRaw);
    if (amount === null) {
      setLocalError("Nominal tidak valid. Contoh: 250000 atau 250rb.");
      return;
    }
    if (!dueDate) {
      setLocalError("Tanggal jatuh tempo wajib diisi.");
      return;
    }

    if (isEdit) {
      const result = await action.run(() =>
        api.invoices.update(initial.id, {
          version: initial.version,
          direction,
          counterparty: counterparty.trim(),
          description: description.trim(),
          amount,
          invoiceNumber: invoiceNumber.trim() || undefined,
          issueDate,
          dueDate,
          categoryId: categoryId || undefined,
          notes: notes.trim() || undefined,
        }),
      );
      if (result) onSaved(`Invoice "${result.description}" diperbarui.`);
      return;
    }

    const result = await action.run(() =>
      api.invoices.create({
        direction,
        counterparty: counterparty.trim(),
        description: description.trim(),
        amount,
        invoiceNumber: invoiceNumber.trim() || undefined,
        issueDate,
        dueDate,
        categoryId: categoryId || undefined,
        notes: notes.trim() || undefined,
      }),
    );
    if (result) onSaved(`Invoice "${result.description}" disimpan.`);
  }

  return (
    <Sheet
      open={open}
      onClose={onClose}
      title={isEdit ? "Ubah invoice" : "Invoice baru"}
      description="Invoice belum dibayar tidak mengubah saldo akun sampai ditandai lunas."
      wide
    >
      <form onSubmit={submit} className="space-y-4">
        <Field label="Jenis invoice" htmlFor="invoice-direction">
          <Select
            id="invoice-direction"
            value={direction}
            onChange={(event) => {
              setDirection(event.target.value as InvoiceDirection);
              setCategoryId("");
            }}
          >
            <option value="payable">Tagihan masuk (harus saya bayar)</option>
            <option value="receivable">Invoice keluar (tagihan ke klien)</option>
          </Select>
        </Field>

        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Field
            label={direction === "receivable" ? "Nama klien" : "Vendor atau penerima"}
            htmlFor="invoice-counterparty"
          >
            <Input
              id="invoice-counterparty"
              placeholder={direction === "receivable" ? "PT Maju Jaya" : "PLN atau Pemilik Kos"}
              value={counterparty}
              onChange={(event) => setCounterparty(event.target.value)}
              maxLength={120}
            />
          </Field>

          <Field label="Nomor invoice" hint="Opsional" htmlFor="invoice-number">
            <Input
              id="invoice-number"
              placeholder="INV-2026-001"
              value={invoiceNumber}
              onChange={(event) => setInvoiceNumber(event.target.value)}
              maxLength={64}
            />
          </Field>
        </div>

        <Field label="Deskripsi" htmlFor="invoice-description">
          <Input
            id="invoice-description"
            placeholder="Tagihan listrik November atau Jasa desain web"
            value={description}
            onChange={(event) => setDescription(event.target.value)}
            maxLength={500}
          />
        </Field>

        <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <Field label="Nominal" hint="Contoh: 250rb" htmlFor="invoice-amount">
            <Input
              id="invoice-amount"
              inputMode="decimal"
              placeholder="250000"
              value={amountRaw}
              onChange={(event) => setAmountRaw(event.target.value)}
              className="financial"
            />
          </Field>

          <Field label="Tanggal terbit" htmlFor="invoice-issue-date">
            <Input
              id="invoice-issue-date"
              type="date"
              value={issueDate}
              onChange={(event) => setIssueDate(event.target.value)}
            />
          </Field>

          <Field label="Jatuh tempo" htmlFor="invoice-due-date">
            <Input
              id="invoice-due-date"
              type="date"
              value={dueDate}
              onChange={(event) => setDueDate(event.target.value)}
            />
          </Field>
        </div>

        <Field label="Kategori transaksi saat lunas" hint="Opsional" htmlFor="invoice-category">
          <Select
            id="invoice-category"
            value={categoryId}
            onChange={(event) => setCategoryId(event.target.value)}
          >
            <option value="">Tanpa kategori</option>
            {matchingCategories.map((cat) => (
              <option key={cat.id} value={cat.id}>
                {cat.name}
              </option>
            ))}
          </Select>
        </Field>

        <Field label="Catatan" hint="Opsional" htmlFor="invoice-notes">
          <Textarea
            id="invoice-notes"
            placeholder="Keterangan tambahan"
            value={notes}
            onChange={(event) => setNotes(event.target.value)}
          />
        </Field>

        {localError ? <Alert tone="warning">{localError}</Alert> : null}
        {action.error ? <Alert tone="error">{action.error}</Alert> : null}

        <div className="flex gap-2">
          <Button variant="ghost" onClick={onClose} disabled={action.pending}>
            Batal
          </Button>
          <Button type="submit" loading={action.pending} className="flex-1">
            {isEdit ? "Simpan perubahan" : "Simpan invoice"}
          </Button>
        </div>
      </form>
    </Sheet>
  );
}

function PayInvoiceSheet({
  invoice,
  accounts,
  categories,
  onClose,
  onPaid,
}: {
  invoice: Invoice;
  accounts: Account[];
  categories: Category[];
  onClose: () => void;
  onPaid: (message: string) => void;
}) {
  const action = useAction();
  const defaultAccount = accounts.find((a) => a.isDefault)?.id ?? accounts[0]?.id ?? "";
  const [accountId, setAccountId] = useState(defaultAccount);
  const [categoryId, setCategoryId] = useState(invoice.categoryId ?? "");

  const expectedKind = invoice.direction === "receivable" ? "income" : "expense";
  const matchingCategories = categories.filter((c) => c.kind === expectedKind);

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    const res = await action.run(() =>
      api.invoices.pay(invoice.id, {
        version: invoice.version,
        accountId: accountId || undefined,
        categoryId: categoryId || undefined,
      }),
    );
    if (!res) return;
    const warnText =
      res.warnings.length > 0
        ? " " + res.warnings.map((w) => w.message).join(" ")
        : "";
    onPaid(
      `Invoice "${res.invoice.description}" ditandai lunas dan dicatat sebagai transaksi.${warnText}`,
    );
  }

  return (
    <Sheet
      open
      onClose={onClose}
      title="Tandai invoice lunas"
      description={
        invoice.direction === "receivable"
          ? "Akan mencatat pemasukan sebesar nominal invoice ke akun terpilih."
          : "Akan mencatat pengeluaran sebesar nominal tagihan dari akun terpilih."
      }
    >
      <form onSubmit={submit} className="space-y-4">
        <div className="rounded-lg border border-line bg-surface-low px-4 py-3">
          <p className="text-sm font-semibold text-foreground">{invoice.counterparty}</p>
          <p className="mt-0.5 text-xs text-muted">{invoice.description}</p>
          <p className="financial mt-2 text-lg font-bold text-foreground">
            {formatIDR(invoice.amount)}
          </p>
        </div>

        <Field
          label={invoice.direction === "receivable" ? "Masuk ke akun" : "Dibayar dari akun"}
          htmlFor="pay-invoice-account"
        >
          <Select
            id="pay-invoice-account"
            value={accountId}
            onChange={(event) => setAccountId(event.target.value)}
          >
            {accounts.map((acc) => (
              <option key={acc.id} value={acc.id}>
                {acc.name} ({formatIDR(acc.balance)})
              </option>
            ))}
          </Select>
        </Field>

        <Field label="Kategori" hint="Opsional" htmlFor="pay-invoice-category">
          <Select
            id="pay-invoice-category"
            value={categoryId}
            onChange={(event) => setCategoryId(event.target.value)}
          >
            <option value="">Tanpa kategori</option>
            {matchingCategories.map((cat) => (
              <option key={cat.id} value={cat.id}>
                {cat.name}
              </option>
            ))}
          </Select>
        </Field>

        {action.error ? <Alert tone="error">{action.error}</Alert> : null}

        <div className="flex gap-2">
          <Button variant="ghost" onClick={onClose} disabled={action.pending}>
            Batal
          </Button>
          <Button type="submit" loading={action.pending} className="flex-1">
            Catat pelunasan
          </Button>
        </div>
      </form>
    </Sheet>
  );
}
