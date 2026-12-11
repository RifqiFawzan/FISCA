"use client";

import { useEffect, useId, useRef } from "react";
import { AlertTriangle, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Alert } from "@/components/ui/feedback";

export type ConfirmDialogProps = {
  open: boolean;
  onClose: () => void;
  onConfirm: () => void | Promise<void>;
  title: string;
  description: string;
  itemName?: string;
  itemMeta?: string;
  confirmLabel?: string;
  cancelLabel?: string;
  pending?: boolean;
  error?: string | null;
};

export function ConfirmDialog({
  open,
  onClose,
  onConfirm,
  title,
  description,
  itemName,
  itemMeta,
  confirmLabel = "Ya, hapus",
  cancelLabel = "Batal",
  pending = false,
  error = null,
}: ConfirmDialogProps) {
  const titleId = useId();
  const descId = useId();
  const cancelRef = useRef<HTMLButtonElement>(null);
  const onCloseRef = useRef(onClose);
  const pendingRef = useRef(pending);

  useEffect(() => {
    onCloseRef.current = onClose;
    pendingRef.current = pending;
  });

  useEffect(() => {
    if (!open) return;

    const previousFocus = document.activeElement as HTMLElement | null;
    const previousOverflow = document.body.style.overflow;
    if (previousOverflow !== "hidden") {
      document.body.style.overflow = "hidden";
    }
    cancelRef.current?.focus();

    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !pendingRef.current) {
        onCloseRef.current();
      }
    };
    document.addEventListener("keydown", onKey);

    return () => {
      document.removeEventListener("keydown", onKey);
      document.body.style.overflow = previousOverflow;
      previousFocus?.focus?.();
    };
  }, [open]);

  if (!open) return null;

  return (
    <div className="fixed inset-0 z-[60] flex items-end justify-center sm:items-center sm:p-4">
      <button
        type="button"
        aria-label="Tutup dialog konfirmasi"
        disabled={pending}
        onClick={onClose}
        className="absolute inset-0 bg-black/65"
      />
      <div
        role="alertdialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={descId}
        className="floating-panel relative flex max-h-[90dvh] w-full flex-col rounded-t-xl sm:max-w-md sm:rounded-xl"
      >
        <div className="flex items-start gap-3 border-b border-line px-5 py-4">
          <span
            aria-hidden
            className="grid size-10 shrink-0 place-items-center rounded-full bg-danger/15 text-danger"
          >
            <AlertTriangle className="size-5" />
          </span>
          <div className="min-w-0 flex-1">
            <h2 id={titleId} className="text-base font-semibold text-foreground">
              {title}
            </h2>
            <p id={descId} className="mt-1 text-xs leading-5 text-muted">
              {description}
            </p>
          </div>
          <button
            type="button"
            aria-label="Tutup"
            disabled={pending}
            onClick={onClose}
            className="grid size-11 shrink-0 place-items-center rounded-full text-muted transition-colors hover:bg-surface-high hover:text-foreground disabled:opacity-50"
          >
            <X className="size-4" aria-hidden />
          </button>
        </div>

        {itemName || itemMeta || error ? (
          <div className="min-h-0 space-y-3 overflow-y-auto px-5 py-4">
            {itemName || itemMeta ? (
              <div className="rounded-lg border border-line bg-surface-low px-3.5 py-2.5">
                {itemName ? (
                  <p className="truncate text-sm font-semibold text-foreground">{itemName}</p>
                ) : null}
                {itemMeta ? (
                  <p className="financial mt-0.5 text-xs text-muted">{itemMeta}</p>
                ) : null}
              </div>
            ) : null}
            {error ? <Alert tone="error">{error}</Alert> : null}
          </div>
        ) : null}

        <footer className="pb-safe flex flex-col-reverse gap-2 border-t border-line px-5 py-3.5 sm:flex-row sm:justify-end">
          <Button ref={cancelRef} variant="secondary" disabled={pending} onClick={onClose}>
            {cancelLabel}
          </Button>
          <Button variant="danger" loading={pending} onClick={onConfirm}>
            {confirmLabel}
          </Button>
        </footer>
      </div>
    </div>
  );
}
