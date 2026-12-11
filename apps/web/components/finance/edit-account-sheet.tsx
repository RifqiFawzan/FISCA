"use client";

import { useState } from "react";

import { api, type Account } from "@/lib/api";
import { formatIDR, formatSignedIDR } from "@/lib/format";
import { useAction } from "@/lib/use-api";
import { Button } from "@/components/ui/button";
import { Alert } from "@/components/ui/feedback";
import { Field, Input, Select } from "@/components/ui/field";
import { Segmented } from "@/components/ui/segmented";
import { Sheet } from "@/components/ui/sheet";

export const ACCOUNT_TYPE_LABELS: Record<string, string> = {
  cash: "Tunai",
  bank: "Bank",
  ewallet: "Dompet digital",
  other: "Lainnya",
};

export function accountTypeLabel(type: string): string {
  return ACCOUNT_TYPE_LABELS[type] ?? "Lainnya";
}

const MAX_OPENING_BALANCE = 1_000_000_000_000;

type BalanceEditMode = "reconcile" | "opening";

/**
 * Parses a signed Rupiah integer input (supporting leading "-" and dot/comma
 * thousand separators). Returns null on empty, non-numeric, or out-of-range values.
 */
export function parseSignedRupiah(raw: string): number | null {
  const withoutPrefix = raw.trim().replace(/^rp\s*/i, "").trim();
  if (!withoutPrefix) return null;
  const negative = withoutPrefix.startsWith("-");
  const digits = withoutPrefix.replace(/[^0-9]/g, "");
  if (!digits) return null;
  const magnitude = Number(digits);
  if (!Number.isSafeInteger(magnitude) || magnitude > MAX_OPENING_BALANCE) {
    return null;
  }
  if (magnitude === 0) return 0;
  return negative ? -magnitude : magnitude;
}

export function EditAccountSheet({
  open,
  account,
  onClose,
  onSaved,
}: {
  open: boolean;
  account: Account | null;
  onClose: () => void;
  onSaved: (updated: Account) => void;
}) {
  if (!open || !account) return null;

  return (
    <EditAccountDialog
      key={`${account.id}:${account.name}:${account.type}:${account.openingBalance}:${account.balance}`}
      account={account}
      onClose={onClose}
      onSaved={onSaved}
    />
  );
}

function EditAccountDialog({
  account,
  onClose,
  onSaved,
}: {
  account: Account;
  onClose: () => void;
  onSaved: (updated: Account) => void;
}) {
  const [name, setName] = useState(account.name);
  const [type, setType] = useState(account.type);
  const [mode, setMode] = useState<BalanceEditMode>("reconcile");
  const [amountRaw, setAmountRaw] = useState(String(account.balance));
  const save = useAction();

  // Balance in FISCA is derived as openingBalance + active ledger delta.
  // Adjusting current balance updates openingBalance without polluting cashflow reports.
  const ledgerDelta = account.balance - account.openingBalance;
  const parsedAmount = parseSignedRupiah(amountRaw);
  const nextOpeningBalance =
    parsedAmount === null
      ? null
      : mode === "reconcile"
        ? parsedAmount - ledgerDelta
        : parsedAmount;
  const projectedBalance =
    parsedAmount === null
      ? null
      : mode === "reconcile"
        ? parsedAmount
        : parsedAmount + ledgerDelta;

  const openingWithinBounds =
    nextOpeningBalance !== null &&
    Number.isSafeInteger(nextOpeningBalance) &&
    Math.abs(nextOpeningBalance) <= MAX_OPENING_BALANCE;

  const trimmedName = name.trim();
  const hasNameChange = trimmedName !== account.name;
  const hasTypeChange = type !== account.type;
  const hasOpeningChange =
    nextOpeningBalance !== null && nextOpeningBalance !== account.openingBalance;
  const hasChanges = hasNameChange || hasTypeChange || hasOpeningChange;

  const canSubmit =
    Boolean(trimmedName) &&
    parsedAmount !== null &&
    openingWithinBounds &&
    hasChanges;

  function handleModeChange(nextMode: BalanceEditMode) {
    if (nextMode === mode) return;
    setMode(nextMode);
    if (parsedAmount !== null) {
      setAmountRaw(
        String(nextMode === "opening" ? parsedAmount - ledgerDelta : parsedAmount + ledgerDelta),
      );
      return;
    }
    setAmountRaw(
      nextMode === "reconcile" ? String(account.balance) : String(account.openingBalance),
    );
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (!canSubmit || nextOpeningBalance === null) return;
    const payload: { name?: string; type?: Account["type"]; openingBalance?: number } = {};
    if (hasNameChange) payload.name = trimmedName;
    if (hasTypeChange) payload.type = type;
    if (hasOpeningChange) payload.openingBalance = nextOpeningBalance;

    const updated = await save.run(() => api.accounts.update(account.id, payload));
    if (updated) onSaved(updated);
  }

  return (
    <Sheet
      open
      onClose={save.pending ? () => {} : onClose}
      title="Ubah akun & dompet"
      description="Perbarui nama, jenis dompet, atau sesuaikan saldo agar cocok dengan kondisi asli."
      footer={
        <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
          <Button variant="ghost" onClick={onClose} disabled={save.pending}>
            Batal
          </Button>
          <Button
            type="submit"
            form="edit-account-form"
            loading={save.pending}
            disabled={!canSubmit}
          >
            Simpan perubahan
          </Button>
        </div>
      }
    >
      <form id="edit-account-form" onSubmit={submit} className="space-y-4">
        <Field label="Nama akun" htmlFor="edit-account-name">
          <Input
            id="edit-account-name"
            value={name}
            maxLength={100}
            onChange={(event) => setName(event.target.value)}
            placeholder="Bank BCA"
          />
        </Field>

        <Field label="Jenis" htmlFor="edit-account-type">
          <Select
            id="edit-account-type"
            value={type}
            onChange={(event) => setType(event.target.value as Account["type"])}
          >
            <option value="cash">Tunai</option>
            <option value="bank">Bank</option>
            <option value="ewallet">Dompet digital</option>
            <option value="other">Lainnya</option>
          </Select>
        </Field>

        <Field label="Cara penyesuaian saldo">
          <Segmented<BalanceEditMode>
            value={mode}
            onChange={handleModeChange}
            size="sm"
            className="w-full"
            options={[
              { value: "reconcile", label: "Sesuaikan saldo saat ini" },
              { value: "opening", label: "Ubah saldo awal" },
            ]}
          />
        </Field>

        <Field
          label={mode === "reconcile" ? "Saldo aktual saat ini" : "Saldo awal akun"}
          hint="Rupiah (boleh negatif)"
          htmlFor="edit-account-amount"
        >
          <Input
            id="edit-account-amount"
            type="text"
            autoComplete="off"
            value={amountRaw}
            onChange={(event) => setAmountRaw(event.target.value)}
            className="financial"
            placeholder="0"
          />
        </Field>

        {parsedAmount === null ? (
          <p className="text-xs text-warning">
            Masukkan angka rupiah yang valid (maksimal Rp1 triliun).
          </p>
        ) : !openingWithinBounds ? (
          <p className="text-xs text-warning">
            Saldo awal hasil penyesuaian melebihi batas maksimal Rp1 triliun.
          </p>
        ) : null}

        <div className="space-y-2 rounded-lg border border-line bg-surface-low px-3.5 py-3 text-xs">
          <div className="flex items-center justify-between gap-2">
            <span className="text-muted">Saldo tercatat saat ini</span>
            <span className="financial font-semibold text-foreground">
              {formatIDR(account.balance)}
            </span>
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="text-muted">Mutasi transaksi tercatat</span>
            <span
              className={`financial font-semibold ${
                ledgerDelta > 0
                  ? "text-income"
                  : ledgerDelta < 0
                    ? "text-expense"
                    : "text-foreground"
              }`}
            >
              {formatSignedIDR(ledgerDelta)}
            </span>
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="text-muted">Saldo awal baru</span>
            <span className="financial font-semibold text-foreground">
              {nextOpeningBalance === null ? "-" : formatIDR(nextOpeningBalance)}
            </span>
          </div>
          <div className="flex items-center justify-between gap-2 border-t border-line pt-2">
            <span className="font-medium text-foreground">Saldo akhir setelah disimpan</span>
            <span className="financial text-sm font-bold text-primary">
              {projectedBalance === null ? "-" : formatIDR(projectedBalance)}
            </span>
          </div>
          {projectedBalance !== null && projectedBalance !== account.balance ? (
            <p className="pt-0.5 leading-5 text-muted">
              Selisih {formatSignedIDR(projectedBalance - account.balance)} disesuaikan lewat saldo awal agar laporan pemasukan dan pengeluaran bulanan tetap akurat.
            </p>
          ) : null}
        </div>

        {save.error ? <Alert tone="error">{save.error}</Alert> : null}
      </form>
    </Sheet>
  );
}
