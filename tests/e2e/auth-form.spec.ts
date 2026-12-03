import { test, expect } from "@playwright/test";
import { randomUUID } from "node:crypto";

import { API_BASE, api } from "./helpers";

// Plan.md §12.5 tidak punya alur khusus untuk form masuk, dan selama ini e2e
// selalu menulis token langsung ke localStorage lewat openAs() — sehingga form
// ini tidak pernah tersentuh test. ISSUE-22 menutup celah itu.
//
// Panggilan auth berharga: bucket rate limit endpoint auth sengaja ketat
// (RATE_LIMIT_RPS/4, lihat internal/server/server.go). Akun disiapkan lewat API
// lokal agar alur yang diuji tetap hanya mencakup form masuk.

const PASSWORD = "kata-sandi-e2e-123";

function newEmail(): string {
  // Prefix `e2e-` membuat akun ini terhapus oleh resetTestUsers saat teardown.
  return `e2e-${randomUUID()}@fisca.test`;
}

/** Membuat akun lewat API sebagai persiapan — lebih hemat daripada lewat form. */
async function registerViaApi(email: string, password: string): Promise<void> {
  const res = await fetch(`${API_BASE}/auth/register`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ email, password, displayName: "Persiapan Uji" }),
  });
  if (res.status !== 201) {
    throw new Error(`persiapan register gagal: ${res.status} ${await res.text()}`);
  }
}

test("sign in with a locally provisioned account", async ({ page }) => {
  const email = newEmail();
  await registerViaApi(email, PASSWORD);
  await page.goto("/login");
  await expect(page.getByRole("heading", { name: "Masuk" })).toBeVisible();
  await page.locator("#login-email").fill(email);
  await page.locator("#login-password").fill(PASSWORD);
  await page.getByRole("button", { name: "Masuk", exact: true }).click();

  await expect(page).toHaveURL(/\/home/);

  const token = await page.evaluate(() => localStorage.getItem("fisca.token"));
  expect(token, "token sesi harus tersimpan setelah masuk").toBeTruthy();
  const me = await api(token!, "GET", "/me");
  expect(me.status).toBe(200);
  expect(me.body.data.displayName).toBe("Persiapan Uji");
  expect(me.body.data.email).toBe(email);

  // Keluar mencabut sesi di server, lalu kredensial yang sama bisa masuk lagi.
  await page.goto("/profile");
  await page.getByRole("button", { name: "Keluar" }).click();
  await expect(page).toHaveURL(/\/login/);
  expect(await page.evaluate(() => localStorage.getItem("fisca.token"))).toBeNull();

  await page.locator("#login-email").fill(email);
  await page.locator("#login-password").fill(PASSWORD);
  await page.getByRole("button", { name: "Masuk", exact: true }).click();
  await expect(page).toHaveURL(/\/home/);
});

// Penolakan dari SERVER, bukan validasi klien: akunnya nyata, sandinya salah.
test("sign in shows the server message for a wrong password", async ({ page }) => {
  const email = newEmail();
  await registerViaApi(email, PASSWORD);

  await page.goto("/login");
  await expect(page.getByRole("heading", { name: "Masuk" })).toBeVisible();
  await page.locator("#login-email").fill(email);
  await page.locator("#login-password").fill("kata-sandi-salah-999");
  await page.getByRole("button", { name: "Masuk", exact: true }).click();

  // Pesan seragam untuk semua kasus gagal, agar tidak membocorkan apakah
  // email terdaftar (AC ISSUE-15 #2).
  await expect(
    page.getByRole("alert").filter({ hasText: "Email atau kata sandi salah" }),
  ).toBeVisible();
  await expect(page).toHaveURL(/\/login/);
  expect(await page.evaluate(() => localStorage.getItem("fisca.token"))).toBeNull();
});

// ISSUE-25 #4: AC ISSUE-15 #5 menuntut "Sesi Anda sudah berakhir" saat token
// kedaluwarsa/tidak sah. Sebelumnya hanya diverifikasi manual di browser.
test("an invalid token shows the expired-session message", async ({ page }) => {
  // addInitScript berjalan sebelum skrip aplikasi, jadi token sudah terpasang
  // tepat saat lib/session.ts membacanya.
  await page.addInitScript(() => {
    window.localStorage.setItem("fisca.token", "token-tidak-sah-sudah-lewat-masa-berlaku");
  });

  await page.goto("/home");
  await expect(page.getByText("Sesi Anda sudah berakhir")).toBeVisible();
  await expect(page.getByText("Silakan masuk kembali")).toBeVisible();
});

// ISSUE-25 #5: mata password pada mode MASUK (satu field) — sebelumnya yang
// diuji hanya mode daftar (dua field).
test("password eye works in sign-in mode", async ({ page }) => {
  await page.goto("/login");
  await expect(page.getByRole("heading", { name: "Masuk" })).toBeVisible();

  const password = page.locator("#login-password");
  const eye = page.locator('button[aria-label="Lihat kata sandi"]');

  // Mode masuk hanya punya satu field sandi, jadi satu tombol mata.
  await expect(eye).toHaveCount(1);
  await expect(password).toHaveAttribute("type", "password");

  await eye.click();
  await expect(password).toHaveAttribute("type", "text");
  await expect(page.locator('button[aria-label="Sembunyikan kata sandi"]')).toHaveAttribute(
    "aria-pressed",
    "true",
  );

  await page.locator('button[aria-label="Sembunyikan kata sandi"]').click();
  await expect(password).toHaveAttribute("type", "password");
});
