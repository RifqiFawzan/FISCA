"use client";

import { useState, type FormEvent } from "react";
import { api, errorMessage, useHasToken, type Subscription, type SubscriptionInput } from "@/lib/api";
import { useApi } from "@/lib/use-api";
import { formatIDR } from "@/lib/format";
import { PageHeader } from "@/components/ui/page-header";
import { Button } from "@/components/ui/button";
import { Field, Input, Select, Textarea } from "@/components/ui/field";
import { Alert } from "@/components/ui/feedback";
import { AuthRequiredAlert } from "@/components/ui/auth-required-alert";
import { ConfirmDialog } from "@/components/ui/confirm-dialog";

const blank: SubscriptionInput = { name: "", amount: 0, dueDate: "", cycle: "monthly", notes: "" };
const cycleLabel = { monthly: "Bulanan", yearly: "Tahunan", once: "Sekali" } as const;
function daysUntil(date: string): number {
  const today = new Date();
  const localToday = Date.UTC(today.getFullYear(), today.getMonth(), today.getDate());
  return Math.round((Date.parse(`${date}T00:00:00Z`) - localToday) / 86400000);
}
function dueLabel(date: string): string {
  const days = daysUntil(date);
  if (days < 0) return `Lewat ${-days} hari`;
  if (days === 0) return "Jatuh tempo hari ini";
  return `${days} hari lagi`;
}

export function SubscriptionsView() {
  const items = useApi(() => api.subscriptions.list(), "subscriptions");
  const [form, setForm] = useState<SubscriptionInput>(blank);
  const [editing, setEditing] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [deletingItem, setDeletingItem] = useState<Subscription | null>(null);
  const [deletePending, setDeletePending] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const authed = useHasToken();
  function edit(item: Subscription) {
    setForm({ name: item.name, amount: item.amount, dueDate: item.dueDate, cycle: item.cycle, notes: item.notes });
    setEditing(item.id); setError(null); setOpen(true);
  }
  function close() { setOpen(false); setEditing(null); setForm(blank); setError(null); }
  async function save(event: FormEvent) {
    event.preventDefault(); setPending(true); setError(null);
    try { if (editing) await api.subscriptions.update(editing, form); else await api.subscriptions.create(form); close(); items.reload(); }
    catch (err) { setError(errorMessage(err)); } finally { setPending(false); }
  }
  async function confirmRemoveSubscription() {
    if (!deletingItem) return;
    setDeletePending(true);
    setDeleteError(null);
    try {
      await api.subscriptions.remove(deletingItem.id);
      setDeletingItem(null);
      items.reload();
    } catch (err) {
      setDeleteError(errorMessage(err));
    } finally {
      setDeletePending(false);
    }
  }
  if (!authed) {
    return (
      <main className="mx-auto max-w-5xl space-y-6 px-4 py-6 sm:px-8 sm:py-8">
        <PageHeader title="Langganan" />
        <AuthRequiredAlert />
      </main>
    );
  }

  return (
    <main className="mx-auto max-w-5xl space-y-6 px-4 py-6 sm:px-8 sm:py-8">
      <PageHeader title="Langganan" description="Simpan tanggal tagihan layanan AI dan langganan lain di satu tempat." action={<Button onClick={() => { close(); setOpen(true); }}>Tambah langganan</Button>} />
      <p className="text-sm text-muted">Pengingat tampil saat Anda membuka halaman ini. Perbarui tanggal setelah pembayaran; pencatatan ini tidak membuat transaksi otomatis.</p>
      {error && <Alert tone="error" title="Tidak dapat menyimpan perubahan">{error}</Alert>}
      {open && <form onSubmit={save} className="space-y-4 rounded-xl border border-line bg-surface p-5">
        <h2 className="text-lg font-semibold">{editing ? "Ubah langganan" : "Tambah langganan"}</h2>
        <Field label="Nama layanan" htmlFor="sub-name"><Input id="sub-name" required maxLength={150} value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="Contoh: layanan AI" /></Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Nominal (Rp)" htmlFor="sub-amount"><Input id="sub-amount" type="number" min="1" step="1" required value={form.amount || ""} onChange={(e) => setForm({ ...form, amount: Number(e.target.value) })} /></Field>
          <Field label="Jatuh tempo berikutnya" htmlFor="sub-date"><Input id="sub-date" type="date" required value={form.dueDate} onChange={(e) => setForm({ ...form, dueDate: e.target.value })} /></Field>
        </div>
        <Field label="Siklus" htmlFor="sub-cycle"><Select id="sub-cycle" value={form.cycle} onChange={(e) => setForm({ ...form, cycle: e.target.value as SubscriptionInput["cycle"] })}><option value="monthly">Bulanan</option><option value="yearly">Tahunan</option><option value="once">Sekali</option></Select></Field>
        <Field label="Catatan" htmlFor="sub-notes"><Textarea id="sub-notes" maxLength={1000} value={form.notes} onChange={(e) => setForm({ ...form, notes: e.target.value })} /></Field>
        <div className="flex gap-2"><Button type="submit" loading={pending}>Simpan</Button><Button variant="secondary" onClick={close} disabled={pending}>Batal</Button></div>
      </form>}
      {items.loading && <p className="text-sm text-muted">Memuat langganan…</p>}
      {items.error && <Alert tone="error" title="Langganan tidak dapat dimuat">{items.error} <button className="underline" onClick={items.reload}>Coba lagi</button></Alert>}
      {items.data?.length === 0 && <div className="rounded-xl border border-line bg-surface p-6"><p>Belum ada langganan.</p><p className="mt-1 text-sm text-muted">Tambahkan layanan untuk melihat tanggal tagihannya.</p></div>}
      <ul className="space-y-3">{items.data?.map((item) => <li key={item.id} className="rounded-xl border border-line bg-surface p-5">
        <div className="flex flex-wrap items-start justify-between gap-3"><div><h2 className="font-semibold">{item.name}</h2><p className="mt-1 text-sm text-muted">{cycleLabel[item.cycle]} · {new Intl.DateTimeFormat("id-ID", { dateStyle: "long", timeZone: "UTC" }).format(new Date(`${item.dueDate}T00:00:00Z`))}</p></div><p className="financial font-semibold">{formatIDR(item.amount)}</p></div>
        <p className={`mt-3 text-sm font-medium ${daysUntil(item.dueDate) <= 7 ? "text-warning" : "text-muted"}`}>{dueLabel(item.dueDate)}</p>
        {item.notes && <p className="mt-2 whitespace-pre-wrap text-sm text-muted">{item.notes}</p>}
        <div className="mt-3 flex flex-wrap gap-2">
          <Button variant="secondary" size="sm" onClick={() => edit(item)}>Ubah</Button>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              setDeleteError(null);
              setDeletingItem(item);
            }}
          >
            Hapus
          </Button>
        </div>
      </li>)}</ul>
      <ConfirmDialog
        open={deletingItem !== null}
        onClose={() => setDeletingItem(null)}
        onConfirm={confirmRemoveSubscription}
        pending={deletePending}
        error={deleteError}
        title="Hapus langganan ini?"
        description="Jadwal pengingat tagihan untuk layanan ini akan dihapus permanen. Transaksi yang sudah tercatat tidak berubah."
        itemName={deletingItem?.name}
        itemMeta={
          deletingItem
            ? `${formatIDR(deletingItem.amount)} · ${cycleLabel[deletingItem.cycle]}`
            : undefined
        }
        confirmLabel="Ya, hapus langganan"
      />
    </main>
  );
}
