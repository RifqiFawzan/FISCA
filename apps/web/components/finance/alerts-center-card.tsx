"use client";

import { useEffect, useState, useSyncExternalStore } from "react";
import Link from "next/link";
import { AlertTriangle, Bell, CheckCircle2, Clock3, Info } from "lucide-react";

import type { AlertItem, AlertsSummary } from "@/lib/api";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Alert, RetryButton, Skeleton } from "@/components/ui/feedback";
import { Badge } from "@/components/ui/progress";

export type BrowserNotificationPermission = "unsupported" | NotificationPermission;

const EMPTY_LIST: string[] = [];
const dismissedListeners = new Set<() => void>();
const permissionListeners = new Set<() => void>();

let cachedDismissKey = "";
let cachedDismissRaw: string | null = null;
let cachedDismissList: string[] = EMPTY_LIST;

function localTodayKey(): string {
  const d = new Date();
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

function dismissStorageKey(): string {
  return `fisca:alerts:dismissed:${localTodayKey()}`;
}

function notifyDismissListeners() {
  for (const listener of dismissedListeners) listener();
}

function getDismissedSnapshot(): string[] {
  if (typeof window === "undefined") return EMPTY_LIST;
  const key = dismissStorageKey();
  let raw: string | null = null;
  try {
    raw = window.localStorage.getItem(key);
  } catch {
    return EMPTY_LIST;
  }
  if (key === cachedDismissKey && raw === cachedDismissRaw) {
    return cachedDismissList;
  }
  cachedDismissKey = key;
  cachedDismissRaw = raw;
  if (!raw) {
    cachedDismissList = EMPTY_LIST;
    return cachedDismissList;
  }
  try {
    const parsed = JSON.parse(raw);
    cachedDismissList = Array.isArray(parsed)
      ? parsed.filter((item): item is string => typeof item === "string")
      : EMPTY_LIST;
  } catch {
    cachedDismissList = EMPTY_LIST;
  }
  return cachedDismissList;
}

function getDismissedServerSnapshot(): string[] {
  return EMPTY_LIST;
}

function subscribeDismissed(listener: () => void): () => void {
  dismissedListeners.add(listener);
  const onStorage = (event: StorageEvent) => {
    if (!event.key || event.key.startsWith("fisca:alerts:dismissed:")) {
      listener();
    }
  };
  if (typeof window !== "undefined") {
    window.addEventListener("storage", onStorage);
  }
  return () => {
    dismissedListeners.delete(listener);
    if (typeof window !== "undefined") {
      window.removeEventListener("storage", onStorage);
    }
  };
}

function dismissAlertToday(id: string) {
  if (typeof window === "undefined") return;
  const key = dismissStorageKey();
  const current = getDismissedSnapshot();
  if (current.includes(id)) return;
  const next = [...current, id];
  try {
    window.localStorage.setItem(key, JSON.stringify(next));
  } catch {
    return;
  }
  notifyDismissListeners();
}

function restoreDismissedAlertsToday() {
  if (typeof window === "undefined") return;
  const key = dismissStorageKey();
  try {
    window.localStorage.removeItem(key);
  } catch {
    return;
  }
  notifyDismissListeners();
}

function getPermissionSnapshot(): BrowserNotificationPermission {
  if (typeof window === "undefined" || !("Notification" in window)) {
    return "unsupported";
  }
  return window.Notification.permission;
}

function getPermissionServerSnapshot(): BrowserNotificationPermission {
  return "unsupported";
}

function subscribePermission(listener: () => void): () => void {
  permissionListeners.add(listener);
  if (typeof window === "undefined") {
    return () => {
      permissionListeners.delete(listener);
    };
  }
  const handleVisibility = () => listener();
  window.addEventListener("focus", handleVisibility);
  document.addEventListener("visibilitychange", handleVisibility);
  return () => {
    permissionListeners.delete(listener);
    window.removeEventListener("focus", handleVisibility);
    document.removeEventListener("visibilitychange", handleVisibility);
  };
}

export function useBrowserNotificationPermission(): BrowserNotificationPermission {
  return useSyncExternalStore(
    subscribePermission,
    getPermissionSnapshot,
    getPermissionServerSnapshot,
  );
}

export async function requestBrowserNotificationPermission(): Promise<BrowserNotificationPermission> {
  if (typeof window === "undefined" || !("Notification" in window)) {
    return "unsupported";
  }
  const res = await window.Notification.requestPermission();
  for (const listener of permissionListeners) listener();
  return res;
}

export function sendTestBrowserNotification(): boolean {
  if (
    typeof window === "undefined" ||
    !("Notification" in window) ||
    window.Notification.permission !== "granted"
  ) {
    return false;
  }
  new window.Notification("Pengingat FISCA aktif", {
    body: "Notifikasi akan tampil di browser selama halaman FISCA terbuka.",
    tag: "fisca-test-notification",
  });
  return true;
}

const SEVERITY_META: Record<
  AlertItem["severity"],
  { tone: "danger" | "warning" | "info"; label: string }
> = {
  critical: { tone: "danger", label: "Kritis" },
  warning: { tone: "warning", label: "Perhatian" },
  info: { tone: "info", label: "Info" },
};

function severityIcon(severity: AlertItem["severity"], category: AlertItem["category"]) {
  if (severity === "critical") {
    return <AlertTriangle className="mt-0.5 size-4 shrink-0 text-danger" aria-hidden />;
  }
  if (category === "daily_logging") {
    return <Clock3 className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden />;
  }
  if (severity === "warning") {
    return <AlertTriangle className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden />;
  }
  return <Info className="mt-0.5 size-4 shrink-0 text-ai" aria-hidden />;
}

export function HomeAlertsPanel({
  data,
  loading,
  error,
  onRetry,
  onQuickRecord,
}: {
  data: AlertsSummary | null;
  loading: boolean;
  error: string | null;
  onRetry: () => void;
  onQuickRecord: () => void;
}) {
  const [showAll, setShowAll] = useState(false);
  const dismissedIds = useSyncExternalStore(
    subscribeDismissed,
    getDismissedSnapshot,
    getDismissedServerSnapshot,
  );
  const permission = useBrowserNotificationPermission();

  useEffect(() => {
    if (!data || permission !== "granted") return;
    if (typeof window === "undefined" || !("Notification" in window)) return;

    const notifyKey = `fisca:browser-notified:${localTodayKey()}`;
    let sent: string[] = [];
    try {
      const raw = window.localStorage.getItem(notifyKey);
      if (raw) {
        const parsed = JSON.parse(raw);
        if (Array.isArray(parsed)) {
          sent = parsed.filter((v): v is string => typeof v === "string");
        }
      }
    } catch {
      sent = [];
    }

    const urgent = data.items.filter(
      (item) =>
        !dismissedIds.includes(item.id) &&
        !sent.includes(item.id) &&
        (item.severity === "critical" ||
          item.category === "daily_logging" ||
          item.id === "payable_overdue" ||
          item.id === "receivable_overdue"),
    );

    if (urgent.length === 0) return;

    for (const item of urgent.slice(0, 2)) {
      new window.Notification(item.title, {
        body: item.message,
        tag: `fisca:${item.id}`,
      });
    }

    try {
      const updated = Array.from(new Set([...sent, ...urgent.map((i) => i.id)]));
      window.localStorage.setItem(notifyKey, JSON.stringify(updated));
    } catch {
      // Ignore storage write errors in restricted browsing modes.
    }
  }, [data, permission, dismissedIds]);

  if (loading && !data) {
    return <Skeleton className="h-14" />;
  }

  if (error && !data) {
    return (
      <Alert
        tone="error"
        title="Pengingat gagal dimuat"
        action={<RetryButton onClick={onRetry} />}
      >
        {error}
      </Alert>
    );
  }

  if (!data) return null;

  const visibleItems = data.items.filter((item) => !dismissedIds.includes(item.id));
  const hiddenCount = data.items.length - visibleItems.length;

  if (visibleItems.length === 0) {
    let statusMessage = "Tidak ada tagihan jatuh tempo atau alert cashflow saat ini.";
    if (data.dailyLogging.loggedToday) {
      statusMessage = `Sudah ada ${data.dailyLogging.todayCount} catatan transaksi hari ini.`;
    } else if (!data.dailyLogging.enabled) {
      statusMessage = "Pengingat harian nonaktif, tidak ada tagihan mendesak.";
    }

    return (
      <Card>
        <CardBody className="flex flex-wrap items-center justify-between gap-3 py-3">
          <div className="flex min-w-0 items-center gap-2.5">
            <CheckCircle2 className="size-4 shrink-0 text-income" aria-hidden />
            <div className="min-w-0">
              <p className="text-sm font-semibold text-foreground">Semua pengingat beres</p>
              <p className="text-xs text-muted">{statusMessage}</p>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            {hiddenCount > 0 ? (
              <button
                type="button"
                onClick={restoreDismissedAlertsToday}
                className="inline-flex min-h-11 items-center text-xs font-semibold text-muted hover:text-foreground hover:underline"
              >
                Tampilkan yang ditunda ({hiddenCount})
              </button>
            ) : null}
            <Link
              href="/profile#pengingat"
              className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
            >
              Atur pengingat
            </Link>
          </div>
        </CardBody>
      </Card>
    );
  }

  const visibleCrit = visibleItems.filter((item) => item.severity === "critical").length;
  const visibleWarn = visibleItems.filter((item) => item.severity === "warning").length;
  const visibleInfo = visibleItems.filter((item) => item.severity === "info").length;

  const summaryParts: string[] = [];
  if (visibleCrit > 0) summaryParts.push(`${visibleCrit} kritis`);
  if (visibleWarn > 0) summaryParts.push(`${visibleWarn} perhatian`);
  if (visibleInfo > 0) summaryParts.push(`${visibleInfo} info`);

  const shownItems = showAll ? visibleItems : visibleItems.slice(0, 3);

  return (
    <Card>
      <CardHeader
        title="Pengingat & peringatan"
        description={summaryParts.join(", ")}
        icon={<Bell className="size-5" aria-hidden />}
        action={
          <Link
            href="/profile#pengingat"
            className="inline-flex min-h-11 min-w-11 items-center justify-end text-xs font-semibold text-primary hover:underline"
          >
            Atur pengingat
          </Link>
        }
      />
      <CardBody className="space-y-3">
        <ul className="space-y-2.5">
          {shownItems.map((item) => {
            const meta = SEVERITY_META[item.severity] ?? SEVERITY_META.info;
            return (
              <li
                key={item.id}
                className="rounded-lg border border-line bg-surface-low p-3.5"
              >
                <div className="flex items-start gap-2.5">
                  {severityIcon(item.severity, item.category)}
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge tone={meta.tone}>{meta.label}</Badge>
                      <p className="text-sm font-semibold text-foreground">{item.title}</p>
                    </div>
                    <p className="mt-1.5 text-xs leading-5 text-muted">{item.message}</p>
                    <div className="mt-2.5 flex flex-wrap items-center gap-3">
                      {item.category === "daily_logging" ? (
                        <>
                          <Button type="button" size="sm" onClick={onQuickRecord}>
                            Catat sekarang
                          </Button>
                          <Link
                            href={item.actionHref}
                            className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
                          >
                            Lewat Asisten
                          </Link>
                        </>
                      ) : (
                        <Link
                          href={item.actionHref}
                          className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
                        >
                          {item.actionLabel}
                        </Link>
                      )}
                      {item.severity !== "critical" ? (
                        <button
                          type="button"
                          onClick={() => dismissAlertToday(item.id)}
                          className="inline-flex min-h-11 items-center text-xs font-medium text-muted hover:text-foreground hover:underline"
                        >
                          Tunda hari ini
                        </button>
                      ) : null}
                    </div>
                  </div>
                </div>
              </li>
            );
          })}
        </ul>

        {visibleItems.length > 3 ? (
          <button
            type="button"
            onClick={() => setShowAll((open) => !open)}
            aria-expanded={showAll}
            className="inline-flex min-h-11 items-center text-xs font-semibold text-primary hover:underline"
          >
            {showAll
              ? "Tampilkan ringkas"
              : `Tampilkan semua (${visibleItems.length})`}
          </button>
        ) : null}
      </CardBody>
    </Card>
  );
}

export function CashflowAlertBanner({
  data,
  error,
  onRetry,
}: {
  data: AlertsSummary | null;
  error: string | null;
  onRetry: () => void;
}) {
  if (error && !data) {
    return (
      <Alert
        tone="error"
        title="Peringatan cashflow gagal dimuat"
        action={<RetryButton onClick={onRetry} />}
      >
        {error}
      </Alert>
    );
  }

  if (!data || !data.cashflow.enabled) return null;

  const cashflowItems = data.items.filter((item) => item.category === "cashflow");
  if (cashflowItems.length === 0) return null;

  const isCritical = data.cashflow.status === "critical";

  return (
    <Alert
      tone={isCritical ? "error" : "warning"}
      title={
        isCritical
          ? "Peringatan: arus kas sedang tertekan"
          : "Perhatian: tanda penurunan arus kas"
      }
      action={
        <Link
          href="/profile#pengingat"
          className="inline-flex min-h-11 items-center text-xs font-semibold text-foreground underline underline-offset-4"
        >
          Atur alert
        </Link>
      }
    >
      <ul className="mt-1 space-y-1.5 text-xs leading-5 text-foreground/90">
        {cashflowItems.map((item) => (
          <li key={item.id}>
            <span className="font-semibold text-foreground">{item.title}:</span>{" "}
            {item.message}
          </li>
        ))}
      </ul>
    </Alert>
  );
}
