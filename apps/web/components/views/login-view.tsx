"use client";

import { useState } from "react";
import Image from "next/image";
import { useRouter } from "next/navigation";
import { Eye, EyeOff, LogIn } from "lucide-react";

import { signIn, useSessionExpired, useToken, SessionError } from "@/lib/session";
import { Button } from "@/components/ui/button";
import { Field, Input } from "@/components/ui/field";
import { Alert } from "@/components/ui/feedback";

/**
 * Kata sandi dengan tombol mata, supaya pengguna bisa memeriksa apa yang sedang
 * diketik. Tombolnya `type="button"` agar tidak ikut meng-submit form, punya
 * `aria-label` dan `aria-pressed` untuk pembaca layar, dan tingginya mengikuti
 * input (44px) agar tetap nyaman disentuh.
 */
function PasswordInput({
  id,
  autoComplete,
  value,
  onChange,
}: {
  id: string;
  autoComplete: string;
  value: string;
  onChange: (value: string) => void;
}) {
  const [visible, setVisible] = useState(false);

  return (
    <div className="relative">
      <Input
        id={id}
        type={visible ? "text" : "password"}
        autoComplete={autoComplete}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        className="pr-11"
      />
      <button
        type="button"
        onClick={() => setVisible((current) => !current)}
        aria-label={visible ? "Sembunyikan kata sandi" : "Lihat kata sandi"}
        aria-pressed={visible}
        className="absolute inset-y-0 right-0 flex w-11 items-center justify-center text-muted transition-colors hover:text-foreground"
      >
        {visible ? (
          <EyeOff className="size-4" aria-hidden />
        ) : (
          <Eye className="size-4" aria-hidden />
        )}
      </button>
    </div>
  );
}

/**
 * Masuk dengan auth lokal (ISSUE-15): kredensial dikirim ke API FISCA sendiri,
 * bukan ke penyedia pihak ketiga. Tidak ada lagi jalur tempel token dev.
 */
export function LoginView() {
  const router = useRouter();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const token = useToken();
  const alreadySignedIn = token.length > 0;
  const sessionExpired = useSessionExpired();

  function goHome() {
    router.push("/home");
    router.refresh();
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setError(null);

    if (!email.trim() || !password) {
      setError("Email dan kata sandi wajib diisi.");
      return;
    }

    setPending(true);
    try {
      await signIn(email.trim(), password);
      goHome();
    } catch (err) {
      setError(
        err instanceof SessionError
          ? err.message
          : "Autentikasi gagal. Coba lagi sebentar lagi.",
      );
    } finally {
      setPending(false);
    }
  }

  return (
    <main className="flex min-h-dvh items-center justify-center bg-canvas px-4 py-10">
      <div className="w-full max-w-sm">
        <div className="mb-6 flex items-center gap-3">
          <span className="rounded-md bg-white p-1.5">
            <Image
              src="/brand/fisca-wordmark.png"
              alt="FISCA — Keuangan pribadi yang lebih jernih"
              width={210}
              height={70}
              priority
              className="h-[54px] w-[162px] object-contain"
            />
          </span>
        </div>

        <div className="glass-panel rounded-xl px-5 py-6">
          <h1 className="text-xl font-bold">Masuk</h1>
          <p className="mt-1 text-sm text-muted">Lanjutkan dengan email Anda.</p>

          {alreadySignedIn ? (
            <div className="mt-4">
              <Alert tone="info" title="Anda sudah masuk">
                Kembali ke aplikasi, atau keluar dulu dari Profil sebelum ganti akun.
              </Alert>
            </div>
          ) : null}

          {!alreadySignedIn && !error && sessionExpired ? (
            <div className="mt-4">
              <Alert tone="warning" title="Sesi Anda sudah berakhir">
                Silakan masuk kembali untuk melanjutkan.
              </Alert>
            </div>
          ) : null}

          {error ? (
            <div className="mt-4">
              <Alert tone="error">{error}</Alert>
            </div>
          ) : null}
          <form onSubmit={submit} className="mt-5 space-y-4">
            <Field label="Email" htmlFor="login-email">
              <Input
                id="login-email"
                type="email"
                autoComplete="email"
                placeholder="nama@email.com"
                value={email}
                onChange={(event) => setEmail(event.target.value)}
              />
            </Field>

            <Field label="Kata sandi" htmlFor="login-password">
              <PasswordInput
                id="login-password"
                autoComplete="current-password"
                value={password}
                onChange={setPassword}
              />
            </Field>

            <Button
              type="submit"
              loading={pending}
              className="w-full"
              icon={<LogIn className="size-4" aria-hidden />}
            >
              Masuk
            </Button>
          </form>
        </div>

        <p className="mt-5 text-center text-xs text-muted">
          Data keuangan Anda tidak pernah ditulis model AI.
        </p>
      </div>
    </main>
  );
}
