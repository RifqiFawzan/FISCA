"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { Bell, Globe, LogOut, Pencil, Plus, Tag, Trash2, UserRound, Wallet } from "lucide-react";

import { api, errorMessage, useHasToken, type Account, type Category, type User } from "@/lib/api";
import { signOut } from "@/lib/session";
import { useAction, useApi } from "@/lib/use-api";
import { formatIDR, formatDayMonthYear } from "@/lib/format";
import {
  requestBrowserNotificationPermission,
  sendTestBrowserNotification,
  useBrowserNotificationPermission,
} from "@/components/finance/alerts-center-card";
import { EditAccountSheet, accountTypeLabel } from "@/components/finance/edit-account-sheet";
import { PageHeader } from "@/components/ui/page-header";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Alert, RetryButton, Skeleton } from "@/components/ui/feedback";
import { AuthRequiredAlert } from "@/components/ui/auth-required-alert";
import { Field, Input, Select } from "@/components/ui/field";
import { Badge } from "@/components/ui/progress";
import { Sheet } from "@/components/ui/sheet";
import { ConfirmDialog } from "@/components/ui/confirm-dialog";

export function ProfileView() {
  const state = useApi(
    () =>
      Promise.all([
        api.me.get(),
        api.accounts.list(),
        api.categories.list(),
      ]).then(([me, accounts, categories]) => ({ me, accounts, categories })),
    "profile:main",
  );
  const alerts = useApi(() => api.analytics.alerts(), "analytics:alerts", {
    staleTimeMs: 30_000,
  });
  const action = useAction();
  const router = useRouter();
  const [accountOpen, setAccountOpen] = useState(false);
  const [editingAccount, setEditingAccount] = useState<Account | null>(null);
  const [categoryOpen, setCategoryOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);
  const [confirmTarget, setConfirmTarget] = useState<
    { kind: "account"; item: Account } | { kind: "category"; item: Category } | null
  >(null);
  const [confirmPending, setConfirmPending] = useState(false);
  const [confirmError, setConfirmError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const authed = useHasToken();

  const data = state.data;

  async function setDefault(id: string) {
    setNotice(null);
    const result = await action.run(() => api.accounts.setDefault(id), "Akun utama diperbarui.");
    if (result) state.reload();
  }

  async function confirmArchive() {
    if (!confirmTarget) return;
    setConfirmPending(true);
    setConfirmError(null);
    try {
      if (confirmTarget.kind === "account") {
        await api.accounts.archive(confirmTarget.item.id);
        setNotice(`Akun "${confirmTarget.item.name}" diarsipkan.`);
      } else {
        await api.categories.archive(confirmTarget.item.id);
        setNotice(`Kategori "${confirmTarget.item.name}" diarsipkan.`);
      }
      setConfirmTarget(null);
      state.reload();
    } catch (err) {
      setConfirmError(errorMessage(err));
    } finally {
      setConfirmPending(false);
    }
  }

  if (!authed) {
    return (
      <div className="space-y-6">
        <PageHeader title="Profil & Pengaturan" />
        <AuthRequiredAlert />
      </div>
    );
  }

  return (
    <div className="space-y-5">
      <PageHeader title="Profil & Pengaturan" description="Kelola identitas, akun, kategori, dan akses API." />

      {action.error ? <Alert tone="error">{action.error}</Alert> : null}
      {notice ?? action.success ? <Alert tone="success">{notice ?? action.success}</Alert> : null}

      {state.loading && !data ? (
        <div className="space-y-4">
          <Skeleton className="h-36" />
          <Skeleton className="h-48" />
          <Skeleton className="h-48" />
        </div>
      ) : state.error && !data ? (
        <Alert tone="error" title="Profil gagal dimuat" action={<RetryButton onClick={state.reload} />}>
          {state.error}
        </Alert>
      ) : data ? (
        <div className="grid grid-cols-1 gap-5 xl:grid-cols-12 xl:items-start">
          <div className="flex min-w-0 flex-col gap-5 xl:col-span-4 xl:col-start-9">
            <Card>
              <CardBody className="flex flex-wrap items-center gap-4">
                <span className="grid size-14 shrink-0 place-items-center rounded-full bg-gradient-to-br from-primary to-primary-deep text-xl font-bold text-on-primary">
                  {data.me.displayName.slice(0, 1).toUpperCase()}
                </span>
                <div className="min-w-0 flex-1">
                  <p className="truncate text-lg font-semibold">{data.me.displayName}</p>
                  <p className="truncate text-sm text-muted">{data.me.email || "Akun lokal"}</p>
                  <p className="mt-1 flex flex-wrap gap-1.5">
                    <Badge>{data.me.timezone}</Badge>
                    <Badge>{data.me.baseCurrency}</Badge>
                    <Badge tone="primary">{data.me.locale}</Badge>
                  </p>
                </div>
                <Button variant="secondary" icon={<UserRound className="size-4" aria-hidden />} onClick={() => setProfileOpen(true)}>
                  Ubah profil
                </Button>
              </CardBody>
            </Card>

            <Card>
              <CardHeader
                title="Sesi"
                description="Masuk dan keluar dikelola oleh FISCA; sesi dicabut di server."
              />
              <CardBody className="space-y-3">
                <div className="flex flex-wrap gap-2">
                  <Button
                    variant="secondary"
                    icon={<LogOut className="size-4" aria-hidden />}
                    onClick={async () => {
                      await signOut();
                      router.push("/login");
                      router.refresh();
                    }}
                  >
                    Keluar
                  </Button>
                </div>
                <p className="text-xs leading-5 text-muted">
                  Keluar mencabut sesi di server, sehingga token lama langsung ditolak, bukan
                  sekadar dihapus dari browser ini.
                </p>
              </CardBody>
            </Card>

            <Card>
              <CardHeader
                title="Preferensi regional"
                description="Mata uang, siklus bulanan, locale, dan zona waktu."
                icon={<Globe className="size-5" />}
                action={
                  <Button size="sm" variant="secondary" onClick={() => setProfileOpen(true)}>
                    Atur
                  </Button>
                }
              />
              <CardBody>
                <dl className="space-y-2.5 text-sm">
                  <div className="flex items-center justify-between gap-3 rounded-lg border border-line bg-surface-low px-3 py-2.5">
                    <dt className="text-muted">Mata uang utama</dt>
                    <dd className="financial font-semibold">{data.me.baseCurrency}</dd>
                  </div>
                  <div className="flex items-center justify-between gap-3 rounded-lg border border-line bg-surface-low px-3 py-2.5">
                    <dt className="text-muted">Siklus bulanan</dt>
                    <dd className="financial font-semibold">
                      {data.me.paydayDay > 1
                        ? `Mulai tgl ${data.me.paydayDay}`
                        : "Tgl 1 (kalender)"}
                    </dd>
                  </div>
                  <div className="flex items-center justify-between gap-3 rounded-lg border border-line bg-surface-low px-3 py-2.5">
                    <dt className="text-muted">Format locale</dt>
                    <dd className="font-semibold">{data.me.locale}</dd>
                  </div>
                  <div className="flex items-center justify-between gap-3 rounded-lg border border-line bg-surface-low px-3 py-2.5">
                    <dt className="text-muted">Zona waktu</dt>
                    <dd className="font-semibold">{data.me.timezone}</dd>
                  </div>
                </dl>
              </CardBody>
            </Card>

            <Card id="pengingat" className="scroll-mt-6">
              <CardHeader
                title="Pengingat & Notifikasi"
                description="Atur pengingat catat harian, jatuh tempo tagihan, dan alert cashflow."
                icon={<Bell className="size-5" aria-hidden />}
              />
              <CardBody>
                <ReminderSettingsForm
                  key={`${data.me.id}:${data.me.dailyReminderEnabled}:${data.me.dailyReminderHour}:${data.me.billReminderDays}:${data.me.cashflowAlertEnabled}`}
                  me={data.me}
                  dailyStatus={
                    alerts.data
                      ? alerts.data.dailyLogging.loggedToday
                        ? `Sudah tercatat ${alerts.data.dailyLogging.todayCount}x hari ini`
                        : alerts.data.dailyLogging.daysSinceLastLog !== null
                          ? `Terakhir catat ${alerts.data.dailyLogging.daysSinceLastLog} hari lalu`
                          : "Belum ada transaksi tercatat"
                      : undefined
                  }
                  onSaved={() => {
                    state.reload();
                    alerts.reload();
                  }}
                />
              </CardBody>
            </Card>
          </div>

          <div className="flex min-w-0 flex-col gap-5 xl:col-span-8 xl:row-start-1">
            <Card id="akun-dompet" className="scroll-mt-6">
              <CardHeader
                title="Akun & Dompet"
                description="Kelola nama, jenis, dan penyesuaian saldo akun. Saldo tetap dihitung dari saldo awal dan riwayat transaksi."
                icon={<Wallet className="size-5" />}
                action={
                  <Button size="sm" variant="secondary" icon={<Plus className="size-3.5" aria-hidden />} onClick={() => setAccountOpen(true)}>
                    Tambah
                  </Button>
                }
              />
              <CardBody>
                <ul className="divide-y divide-line">
                  {data.accounts.map((account) => (
                    <li key={account.id} className="flex items-center gap-3 py-3">
                      <span
                        aria-hidden
                        className={`grid size-9 shrink-0 place-items-center rounded-lg bg-surface-high text-[11px] font-bold ${
                          account.type === "bank"
                            ? "text-primary"
                            : account.type === "ewallet"
                              ? "text-transfer"
                              : account.type === "cash"
                                ? "text-income"
                                : "text-muted"
                        }`}
                      >
                        {account.name.slice(0, 2).toUpperCase()}
                      </span>
                      {/* Dua baris tetap: identitas + saldo di atas, meta +
                          aksi di bawah. Baris tidak pernah membungkus
                          berantakan di layar sempit (antislop layoutmobile). */}
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center justify-between gap-3">
                          <p className="flex min-w-0 items-center gap-2 text-sm font-medium">
                            <span className="truncate">{account.name}</span>
                            {account.isDefault ? <Badge tone="primary">Utama</Badge> : null}
                          </p>
                          <span className="financial shrink-0 text-sm font-semibold">
                            {formatIDR(account.balance)}
                          </span>
                        </div>
                        <div className="mt-1 flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
                          <p className="min-w-0 truncate text-xs text-muted">
                            {accountTypeLabel(account.type)} · dibuat {formatDayMonthYear(account.createdAt)}
                          </p>
                          <div className="flex shrink-0 items-center gap-1">
                            {!account.isDefault ? (
                              <Button size="sm" variant="ghost" onClick={() => setDefault(account.id)}>
                                Jadikan utama
                              </Button>
                            ) : null}
                            <Button
                              size="sm"
                              variant="ghost"
                              className="min-w-11"
                              aria-label={`Ubah ${account.name}`}
                              icon={<Pencil className="size-3.5" aria-hidden />}
                              onClick={() => setEditingAccount(account)}
                            >
                              <span className="hidden sm:inline">Ubah</span>
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="min-w-11"
                              aria-label={`Arsipkan ${account.name}`}
                              icon={<Trash2 className="size-3.5" aria-hidden />}
                              onClick={() => {
                                setConfirmError(null);
                                setConfirmTarget({ kind: "account", item: account });
                              }}
                            />
                          </div>
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              </CardBody>
            </Card>

            <Card>
              <CardHeader
                title="Kategori"
                description="Dipakai untuk mengelompokkan pemasukan dan pengeluaran."
                icon={<Tag className="size-5" />}
                action={
                  <Button size="sm" variant="secondary" icon={<Plus className="size-3.5" aria-hidden />} onClick={() => setCategoryOpen(true)}>
                    Tambah
                  </Button>
                }
              />
              <CardBody>
                <ul className="grid grid-cols-1 gap-2 md:grid-cols-2">
                  {data.categories.map((category) => (
                    <li
                      key={category.id}
                      className="flex min-w-0 items-center gap-3 rounded-lg border border-line bg-surface-low/60 px-3 py-2.5"
                    >
                      <span
                        aria-hidden
                        className="size-3 shrink-0 rounded-full"
                        style={{ backgroundColor: category.color ?? (category.kind === "income" ? "#34d399" : "#fb7185") }}
                      />
                      <span className="min-w-0 flex-1 truncate text-sm">{category.name}</span>
                      <Badge tone={category.kind === "income" ? "income" : "neutral"}>
                        {category.kind === "income" ? "Pemasukan" : "Pengeluaran"}
                      </Badge>
                      {!category.isDefault ? (
                        <Button
                          size="sm"
                          variant="ghost"
                          className="min-w-11"
                          aria-label={`Arsipkan ${category.name}`}
                          icon={<Trash2 className="size-3.5" aria-hidden />}
                          onClick={() => {
                            setConfirmError(null);
                            setConfirmTarget({ kind: "category", item: category });
                          }}
                        />
                      ) : null}
                    </li>
                  ))}
                </ul>
              </CardBody>
            </Card>
          </div>
        </div>
      ) : null}

      <AddAccountSheet
        open={accountOpen}
        onClose={() => setAccountOpen(false)}
        onCreated={() => {
          setAccountOpen(false);
          state.reload();
        }}
      />
      <EditAccountSheet
        open={editingAccount !== null}
        account={editingAccount}
        onClose={() => setEditingAccount(null)}
        onSaved={(updated) => {
          setEditingAccount(null);
          setNotice(`Akun "${updated.name}" berhasil diperbarui.`);
          state.reload();
        }}
      />
      <AddCategorySheet
        open={categoryOpen}
        onClose={() => setCategoryOpen(false)}
        onCreated={() => {
          setCategoryOpen(false);
          state.reload();
        }}
      />
      <EditProfileSheet
        key={`${data?.me.id ?? "profile"}:${data?.me.paydayDay ?? 1}:${data?.me.timezone ?? ""}:${data?.me.displayName ?? ""}`}
        open={profileOpen}
        onClose={() => setProfileOpen(false)}
        initial={{
          displayName: data?.me.displayName ?? "",
          timezone: data?.me.timezone ?? "Asia/Jakarta",
          locale: data?.me.locale ?? "id-ID",
          paydayDay: data?.me.paydayDay ?? 1,
        }}
        onSaved={() => {
          setProfileOpen(false);
          state.reload();
        }}
      />
      <ConfirmDialog
        open={confirmTarget !== null}
        onClose={() => setConfirmTarget(null)}
        onConfirm={confirmArchive}
        pending={confirmPending}
        error={confirmError}
        title={confirmTarget?.kind === "account" ? "Arsipkan akun ini?" : "Arsipkan kategori ini?"}
        description={
          confirmTarget?.kind === "account"
            ? "Akun tidak lagi muncul di daftar aktif dan pilihan transaksi baru. Transaksi lama tetap tersimpan di riwayat."
            : "Kategori tidak lagi muncul saat mencatat transaksi baru. Riwayat transaksi lama tetap tersimpan."
        }
        itemName={confirmTarget?.item.name}
        itemMeta={
          confirmTarget?.kind === "account"
            ? `Saldo ${formatIDR(confirmTarget.item.balance)} · ${accountTypeLabel(confirmTarget.item.type)}`
            : confirmTarget?.kind === "category"
              ? confirmTarget.item.kind === "income"
                ? "Kategori pemasukan"
                : "Kategori pengeluaran"
              : undefined
        }
        confirmLabel="Ya, arsipkan"
      />
    </div>
  );
}

function AddAccountSheet({
  open,
  onClose,
  onCreated,
}: {
  open: boolean;
  onClose: () => void;
  onCreated: () => void;
}) {
  const [name, setName] = useState("");
  const [type, setType] = useState("cash");
  const [openingRaw, setOpeningRaw] = useState("0");
  const create = useAction();

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    const openingBalance = Number(openingRaw.replace(/[^0-9]/g, "")) || 0;
    const result = await create.run(() =>
      api.accounts.create({ name: name.trim(), type, openingBalance }),
    );
    if (result) onCreated();
  }

  return (
    <Sheet open={open} onClose={onClose} title="Tambah akun" description="Saldo awal bersifat opsional.">
      <form onSubmit={submit} className="space-y-4">
        <Field label="Nama akun" htmlFor="account-name">
          <Input id="account-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Bank BCA" />
        </Field>
        <Field label="Jenis" htmlFor="account-type">
          <Select id="account-type" value={type} onChange={(e) => setType(e.target.value)}>
            <option value="cash">Tunai</option>
            <option value="bank">Bank</option>
            <option value="ewallet">Dompet digital</option>
            <option value="other">Lainnya</option>
          </Select>
        </Field>
        <Field label="Saldo awal" hint="Rupiah" htmlFor="account-opening">
          <Input id="account-opening" inputMode="numeric" value={openingRaw} onChange={(e) => setOpeningRaw(e.target.value)} className="financial" />
        </Field>
        {create.error ? <Alert tone="error">{create.error}</Alert> : null}
        <Button type="submit" loading={create.pending} className="w-full" disabled={!name.trim()}>
          Simpan akun
        </Button>
      </form>
    </Sheet>
  );
}

function AddCategorySheet({
  open,
  onClose,
  onCreated,
}: {
  open: boolean;
  onClose: () => void;
  onCreated: () => void;
}) {
  const [name, setName] = useState("");
  const [kind, setKind] = useState<"expense" | "income">("expense");
  const [color, setColor] = useState("#4EDEA3");
  const create = useAction();

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    const result = await create.run(() =>
      api.categories.create({ name: name.trim(), kind, color }),
    );
    if (result) onCreated();
  }

  return (
    <Sheet open={open} onClose={onClose} title="Tambah kategori">
      <form onSubmit={submit} className="space-y-4">
        <Field label="Nama kategori" htmlFor="category-name">
          <Input id="category-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Langganan" />
        </Field>
        <Field label="Jenis" htmlFor="category-kind">
          <Select id="category-kind" value={kind} onChange={(e) => setKind(e.target.value as "expense" | "income")}>
            <option value="expense">Pengeluaran</option>
            <option value="income">Pemasukan</option>
          </Select>
        </Field>
        <Field label="Warna" htmlFor="category-color">
          <div className="flex items-center gap-3">
            <input
              id="category-color"
              type="color"
              value={color}
              onChange={(e) => setColor(e.target.value)}
              className="size-11 cursor-pointer rounded-lg border border-line bg-surface-low p-1"
            />
            <span className="financial text-sm text-muted">{color}</span>
          </div>
        </Field>
        {create.error ? <Alert tone="error">{create.error}</Alert> : null}
        <Button type="submit" loading={create.pending} className="w-full" disabled={!name.trim()}>
          Simpan kategori
        </Button>
      </form>
    </Sheet>
  );
}

function EditProfileSheet({
  open,
  onClose,
  initial,
  onSaved,
}: {
  open: boolean;
  onClose: () => void;
  initial: { displayName: string; timezone: string; locale: string; paydayDay: number };
  onSaved: () => void;
}) {
  const [displayName, setDisplayName] = useState(initial.displayName);
  const [timezone, setTimezone] = useState(initial.timezone);
  const [paydayDay, setPaydayDay] = useState(String(initial.paydayDay));
  const save = useAction();

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    const result = await save.run(() =>
      api.me.update({
        displayName: displayName.trim(),
        timezone,
        paydayDay: Number(paydayDay),
      }),
    );
    if (result) onSaved();
  }

  return (
    <Sheet open={open} onClose={onClose} title="Ubah profil">
      <form onSubmit={submit} className="space-y-4">
        <Field label="Nama tampilan" htmlFor="profile-name">
          <Input id="profile-name" value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
        </Field>
        <Field label="Zona waktu" hint="Mempengaruhi periode laporan" htmlFor="profile-tz">
          <Select id="profile-tz" value={timezone} onChange={(e) => setTimezone(e.target.value)}>
            <option value="Asia/Jakarta">Asia/Jakarta (WIB)</option>
            <option value="Asia/Makassar">Asia/Makassar (WITA)</option>
            <option value="Asia/Jayapura">Asia/Jayapura (WIT)</option>
            <option value="UTC">UTC</option>
          </Select>
        </Field>
        <Field
          label="Tanggal mulai siklus / gajian"
          hint="Contoh: tanggal 16 untuk siklus 16 ke 15"
          htmlFor="profile-payday"
        >
          <Select id="profile-payday" value={paydayDay} onChange={(e) => setPaydayDay(e.target.value)}>
            <option value="1">Tanggal 1 (mengikuti bulan kalender)</option>
            {Array.from({ length: 27 }, (_, index) => index + 2).map((day) => (
              <option key={day} value={String(day)}>
                Tanggal {day}
              </option>
            ))}
          </Select>
        </Field>
        {save.error ? <Alert tone="error">{save.error}</Alert> : null}
        <Button type="submit" loading={save.pending} className="w-full" disabled={!displayName.trim()}>
          Simpan perubahan
        </Button>
      </form>
    </Sheet>
  );
}

function ReminderSettingsForm({
  me,
  dailyStatus,
  onSaved,
}: {
  me: User;
  dailyStatus?: string;
  onSaved: () => void;
}) {
  const [dailyEnabled, setDailyEnabled] = useState(me.dailyReminderEnabled);
  const [dailyHour, setDailyHour] = useState(String(me.dailyReminderHour));
  const [billDays, setBillDays] = useState(String(me.billReminderDays));
  const [cashflowEnabled, setCashflowEnabled] = useState(me.cashflowAlertEnabled);
  const [notifFeedback, setNotifFeedback] = useState<string | null>(null);
  const save = useAction();
  const permission = useBrowserNotificationPermission();

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    const result = await save.run(
      () =>
        api.me.update({
          dailyReminderEnabled: dailyEnabled,
          dailyReminderHour: Number(dailyHour),
          billReminderDays: Number(billDays),
          cashflowAlertEnabled: cashflowEnabled,
        }),
      "Pengaturan pengingat disimpan.",
    );
    if (result) onSaved();
  }

  async function enableBrowserNotifications() {
    setNotifFeedback(null);
    const result = await requestBrowserNotificationPermission();
    if (result === "granted") {
      sendTestBrowserNotification();
      setNotifFeedback("Notifikasi browser diaktifkan.");
    } else if (result === "denied") {
      setNotifFeedback("Izin notifikasi ditolak di browser ini.");
    }
  }

  function testBrowserNotification() {
    if (sendTestBrowserNotification()) {
      setNotifFeedback("Notifikasi uji dikirim ke browser.");
    } else {
      setNotifFeedback("Notifikasi browser belum aktif.");
    }
  }

  return (
    <form onSubmit={submit} className="space-y-4">
      <label
        htmlFor="pref-daily-enabled"
        className="flex min-h-11 items-center gap-3 rounded-lg border border-line bg-surface-low px-3.5 py-2.5 text-sm text-foreground"
      >
        <input
          id="pref-daily-enabled"
          type="checkbox"
          checked={dailyEnabled}
          onChange={(event) => setDailyEnabled(event.target.checked)}
          className="size-4 shrink-0 accent-primary"
        />
        <span>Pengingat catat keuangan harian</span>
      </label>

      <Field
        label="Jam pengingat harian"
        htmlFor="pref-daily-hour"
        hint={dailyStatus}
      >
        <Select
          id="pref-daily-hour"
          value={dailyHour}
          disabled={!dailyEnabled}
          onChange={(event) => setDailyHour(event.target.value)}
        >
          {Array.from({ length: 24 }, (_, hour) => (
            <option key={hour} value={String(hour)}>
              {String(hour).padStart(2, "0")}:00
            </option>
          ))}
        </Select>
      </Field>

      <Field
        label="Jarak pengingat jatuh tempo tagihan & langganan"
        htmlFor="pref-bill-days"
      >
        <Select
          id="pref-bill-days"
          value={billDays}
          onChange={(event) => setBillDays(event.target.value)}
        >
          {[1, 2, 3, 5, 7, 14].map((days) => (
            <option key={days} value={String(days)}>
              {days} hari sebelumnya (H-{days})
            </option>
          ))}
        </Select>
      </Field>

      <label
        htmlFor="pref-cashflow-alert"
        className="flex min-h-11 items-center gap-3 rounded-lg border border-line bg-surface-low px-3.5 py-2.5 text-sm text-foreground"
      >
        <input
          id="pref-cashflow-alert"
          type="checkbox"
          checked={cashflowEnabled}
          onChange={(event) => setCashflowEnabled(event.target.checked)}
          className="size-4 shrink-0 accent-primary"
        />
        <span>Alert saat cashflow sedang buruk</span>
      </label>

      {save.error ? <Alert tone="error">{save.error}</Alert> : null}
      {save.success ? <Alert tone="success">{save.success}</Alert> : null}

      <Button type="submit" loading={save.pending} className="w-full">
        Simpan pengaturan pengingat
      </Button>

      <div className="space-y-2.5 border-t border-line pt-4">
        <p className="text-xs font-semibold text-foreground">Notifikasi browser</p>
        <p className="text-xs leading-5 text-muted">
          Opsional. Notifikasi hanya muncul selama halaman FISCA terbuka di browser ini, bukan push latar belakang.
        </p>

        {permission === "default" ? (
          <Button
            type="button"
            variant="secondary"
            size="sm"
            onClick={enableBrowserNotifications}
          >
            Aktifkan notifikasi browser
          </Button>
        ) : permission === "granted" ? (
          <Button
            type="button"
            variant="secondary"
            size="sm"
            onClick={testBrowserNotification}
          >
            Uji notifikasi
          </Button>
        ) : permission === "denied" ? (
          <p className="text-xs leading-5 text-warning">
            Izin notifikasi ditolak. Aktifkan izin notifikasi untuk situs ini di pengaturan browser Anda jika ingin menggunakannya.
          </p>
        ) : (
          <p className="text-xs leading-5 text-muted">
            Browser ini tidak mendukung API notifikasi web. Pengingat tetap tampil di halaman Beranda dan Laporan.
          </p>
        )}

        {notifFeedback ? (
          <p className="text-xs text-muted">{notifFeedback}</p>
        ) : null}
      </div>
    </form>
  );
}
