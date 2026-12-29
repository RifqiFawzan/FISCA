"use client";

import Link from "next/link";

import { useSessionExpired } from "@/lib/session";
import { Alert } from "@/components/ui/feedback";

export function AuthRequiredAlert({
  action = "untuk melanjutkan",
}: {
  action?: string;
}) {
  const expired = useSessionExpired();

  if (expired) {
    return (
      <Alert tone="warning" title="Sesi Anda sudah berakhir">
        Silakan{" "}
        <Link href="/login" className="underline">
          masuk kembali
        </Link>{" "}
        {action}.
      </Alert>
    );
  }

  return (
    <Alert tone="warning" title="Belum masuk">
      <Link href="/login" className="underline">
        Masuk
      </Link>{" "}
      {action}.
    </Alert>
  );
}
