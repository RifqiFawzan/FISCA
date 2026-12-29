/**
 * Typed client for the FISCA API (plan.md §7).
 *
 * The browser talks to the API directly; the session token issued by
 * POST /auth/login lives in localStorage. Every mutating request carries an
 * Idempotency-Key supplied by the caller.
 *
 * A 401 means the session was revoked or expired; errorMessage() turns it into
 * "Sesi Anda sudah berakhir" (AC ISSUE-15 #5).
 */

// Token storage lives in lib/session.ts (auth lokal ISSUE-15). The re-exports
// keep the original import paths working across views.
import { clearApiCache, markApiCacheStale } from "@/lib/api-cache";
import { expireSession, getToken } from "@/lib/session";
import type { components } from "./api.gen";

export { getToken, setToken, hasToken, useHasToken, useSessionExpired } from "@/lib/session";

const BASE_URL =
  process.env.NEXT_PUBLIC_API_BASE_URL?.replace(/\/$/, "") ??
  "http://localhost:8080/api/v1";

export class ApiError extends Error {
  status: number;
  code: string;
  details?: unknown;
  requestId?: string;

  constructor(
    message: string,
    status: number,
    code = "INTERNAL",
    details?: unknown,
    requestId?: string,
  ) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.details = details;
    this.requestId = requestId;
  }
}

export function newIdempotencyKey(): string {
  if (typeof crypto !== "undefined" && "randomUUID" in crypto) {
    return crypto.randomUUID();
  }
  return `idem-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

type Envelope<T> = {
  data: T;
  meta?: { requestId?: string; nextCursor?: string | null };
};

type RequestOptions = {
  method?: "GET" | "POST" | "PATCH" | "DELETE";
  body?: unknown;
  idempotencyKey?: string;
  signal?: AbortSignal;
};

type ErrorPayload = {
  error?: { code?: string; message?: string; details?: unknown; requestId?: string };
};

function parseJsonSafe(text: string): unknown {
  if (!text) return null;
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

function handleUnauthorized(sentToken: string) {
  if (sentToken) {
    expireSession(sentToken);
  } else {
    clearApiCache();
  }
}

function buildApiError(status: number, payload: unknown, fallbackMessage: string): ApiError {
  const failure =
    typeof payload === "object" && payload !== null && !Array.isArray(payload)
      ? (payload as ErrorPayload)
      : null;
  const err = failure?.error;
  const serverMessage =
    typeof err?.message === "string" && err.message.trim() ? err.message : null;
  const defaultMessage =
    status === 502 || status === 503 || status === 504
      ? "Server sedang menyiapkan layanan, coba lagi sebentar."
      : fallbackMessage;
  return new ApiError(
    serverMessage ?? defaultMessage,
    status,
    err?.code ?? "INTERNAL",
    err?.details,
    err?.requestId,
  );
}

async function envelope<T>(path: string, options: RequestOptions = {}): Promise<Envelope<T>> {
  const token = getToken();
  const headers: Record<string, string> = { Accept: "application/json" };
  if (token) headers.Authorization = `Bearer ${token}`;
  if (options.body !== undefined) headers["Content-Type"] = "application/json";
  if (options.idempotencyKey) headers["Idempotency-Key"] = options.idempotencyKey;

  let response: Response;
  try {
    response = await fetch(`${BASE_URL}${path}`, {
      method: options.method ?? "GET",
      headers,
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
      cache: "no-store",
      signal: options.signal,
    });
  } catch {
    throw new ApiError(
      "Tidak bisa terhubung ke server. Periksa koneksi lalu coba lagi.",
      0,
      "NETWORK_ERROR",
    );
  }

  const text = await response.text();
  const payload = parseJsonSafe(text);

  if (!response.ok) {
    if (response.status === 401) handleUnauthorized(token);
    throw buildApiError(response.status, payload, "Terjadi kesalahan pada server.");
  }

  if ((options.method ?? "GET") !== "GET") {
    markApiCacheStale();
  }

  const result = (payload ?? {}) as Envelope<T>;
  return { data: result.data, meta: result.meta };
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const result = await envelope<T>(path, options);
  return result.data;
}

export function errorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    // An expired or revoked token should send the user to sign in again, not
    // show a raw provider message.
    if (error.code === "UNAUTHORIZED" || error.status === 401) {
      return "Sesi Anda sudah berakhir. Silakan masuk kembali.";
    }
    return error.message;
  }
  if (error instanceof Error) return error.message;
  return "Terjadi kesalahan yang tidak terduga.";
}

function query(params: Record<string, string | number | boolean | null | undefined>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const raw = search.toString();
  return raw ? `?${raw}` : "";
}

// ---------------------------------------------------------------------------
// DTOs — aliased from ./api.gen.ts, generated from docs/api/openapi.yaml by
// `npm run gen:api`. The wire shapes therefore cannot drift from the Go
// contract; only the normalisations below are written by hand.
// ---------------------------------------------------------------------------

type Schema = components["schemas"];

export type User = Schema["User"];
export type Account = Schema["Account"];
export type Category = Schema["Category"];
export type Transaction = Schema["Transaction"];
export type Warning = Schema["Warning"];
export type AuditEntry = Schema["AuditEntry"];
export type TransactionDetail = Schema["TransactionDetail"];
export type Summary = Schema["Summary"];
export type CategorySpend = Schema["CategorySpend"];
export type BudgetCategoryStatus = Schema["BudgetCategoryStatus"];
export type Budget = Schema["Budget"];
export type BudgetProposal = Schema["BudgetProposal"];
export type Period = Schema["Period"];
export type MonthlyTotal = Schema["MonthlyTotal"];
export type BurnRate = Schema["BurnRate"];
export type Dashboard = Schema["Dashboard"];
export type FinancialSummary = Schema["FinancialSummary"];
export type LargestTransactions = Schema["LargestTransactions"];
export type UnusualFinding = Schema["UnusualFinding"];
export type UnusualSpending = Schema["UnusualSpending"];
export type CategoryDelta = Schema["CategoryDelta"];
export type SpendingComparison = Schema["SpendingComparison"];
export type CashFlowPoint = Schema["CashFlowPoint"];
export type CashFlow = Schema["CashFlow"];
export type CashFlowForecast = Schema["CashFlowForecast"];
export type EmergencyFundMetric = Schema["EmergencyFundMetric"];
export type DebtRatioMetric = Schema["DebtRatioMetric"];
export type SavingsRateMetric = Schema["SavingsRateMetric"];
export type FinancialHealth = Schema["FinancialHealth"];
export type AlertItem = Schema["AlertItem"];
export type DailyLoggingStatus = Schema["DailyLoggingStatus"];
export type DebtReminderSummary = Schema["DebtReminderSummary"];
export type CashflowAlertSummary = Schema["CashflowAlertSummary"];
export type AlertsSummary = Schema["AlertsSummary"];
export type InvoiceDirection = Schema["InvoiceDirection"];
export type InvoiceStatus = Schema["InvoiceStatus"];
export type Invoice = Schema["Invoice"];
export type CreateInvoicePayload = Schema["CreateInvoiceInput"];
export type UpdateInvoicePayload = Schema["UpdateInvoiceInput"];
export type PayInvoiceResult = Schema["PayInvoiceResult"];
export type SavingsProjection = Schema["SavingsProjection"];
export type SavingsGoal = Schema["SavingsGoal"];
export type PurchaseAdvisor = Schema["PurchaseAdvisor"];
export type SearchFilters = Schema["SearchFilters"];
export type AssistantCard = Schema["AssistantCard"];
export type AssistantReply = Schema["AssistantReply"];
export type Conversation = Schema["Conversation"];
export type AssistantMessage = Schema["AssistantMessage"];

/** Query parameters for GET /transactions (client side, not a wire type). */
export type TransactionFilters = {
  type?: string;
  categoryId?: string;
  accountId?: string;
  q?: string;
  period?: string;
  from?: string;
  to?: string;
  cursor?: string;
  limit?: number;
};

/**
 * A page of transactions. The server returns the next cursor in
 * `meta.nextCursor`; the client normalises an absent cursor to `null` so
 * callers never have to handle `undefined`.
 */
export type TransactionPage = {
  items: Transaction[];
  nextCursor: string | null;
};

/** Search response, normalised the same way as {@link TransactionPage}. */
export type SearchResult = {
  filters: SearchFilters;
  items: Transaction[];
  nextCursor: string | null;
};

/** POST /transactions body. */
export type CreateTransactionPayload = Schema["CreateTransactionInput"];
export type CreateTransactionResult = Schema["CreateTransactionResult"];

export type TransactionExportFormat = "csv" | "xlsx";

export type TransactionExportParams = {
  format?: TransactionExportFormat;
  period?: string;
  type?: "" | "expense" | "income" | "transfer";
  categoryId?: string;
  accountId?: string;
  q?: string;
  from?: string;
  to?: string;
};

export type TransactionExportResult = {
  blob: Blob;
  filename: string;
  rowCount: number | null;
  contentType: string;
};

// ---------------------------------------------------------------------------
// Endpoints
// ---------------------------------------------------------------------------

export type Subscription = components["schemas"]["Subscription"];
export type SubscriptionInput = components["schemas"]["SubscriptionInput"];

export const api = {
  subscriptions: {
    list: () => request<Subscription[]>("/subscriptions"),
    create: (body: SubscriptionInput) => request<Subscription>("/subscriptions", { method: "POST", body }),
    update: (id: string, body: SubscriptionInput) => request<Subscription>(`/subscriptions/${encodeURIComponent(id)}`, { method: "PATCH", body }),
    remove: (id: string) => request<{ deleted: boolean }>(`/subscriptions/${encodeURIComponent(id)}`, { method: "DELETE" }),
  },
  me: {
    get: () => request<User>("/me"),
    update: (body: {
      displayName?: string;
      timezone?: string;
      locale?: string;
      paydayDay?: number;
      dailyReminderEnabled?: boolean;
      dailyReminderHour?: number;
      billReminderDays?: number;
      cashflowAlertEnabled?: boolean;
      completeOnboarding?: boolean;
    }) => request<User>("/me", { method: "PATCH", body }),
  },

  accounts: {
    list: () => request<Account[]>("/accounts"),
    create: (body: { name: string; type: string; openingBalance?: number; isDefault?: boolean }) =>
      request<Account>("/accounts", { method: "POST", body }),
    update: (
      id: string,
      body: { name?: string; type?: string; openingBalance?: number },
    ) => request<Account>(`/accounts/${id}`, { method: "PATCH", body }),
    setDefault: (id: string) =>
      request<Account>(`/accounts/${id}/default`, { method: "POST" }),
    archive: (id: string) =>
      request<{ archived: boolean }>(`/accounts/${id}`, { method: "DELETE" }),
  },

  categories: {
    list: (kind?: "income" | "expense") =>
      request<Category[]>(`/categories${query({ kind })}`),
    create: (body: { name: string; kind: "income" | "expense"; icon?: string; color?: string }) =>
      request<Category>("/categories", { method: "POST", body }),
    update: (id: string, body: { name?: string; icon?: string; color?: string }) =>
      request<Category>(`/categories/${id}`, { method: "PATCH", body }),
    archive: (id: string) =>
      request<{ archived: boolean }>(`/categories/${id}`, { method: "DELETE" }),
  },

  transactions: {
    create: (body: CreateTransactionPayload, idempotencyKey = newIdempotencyKey()) =>
      request<CreateTransactionResult>("/transactions", {
        method: "POST",
        body,
        idempotencyKey,
      }),
    list: async (filters: TransactionFilters = {}) => {
      const result = await envelope<{ items: Transaction[] }>(
        `/transactions${query({ ...filters })}`,
      );
      return {
        items: result.data.items ?? [],
        nextCursor: result.meta?.nextCursor ?? null,
      } satisfies TransactionPage;
    },
    search: async (q: string, limit = 20) => {
      const result = await envelope<{
        filters: SearchFilters;
        items: Transaction[];
      }>(`/transactions/search${query({ q, limit })}`);
      return {
        filters: result.data.filters,
        items: result.data.items ?? [],
        nextCursor: result.meta?.nextCursor ?? null,
      } satisfies SearchResult;
    },
    get: (id: string) => request<TransactionDetail>(`/transactions/${id}`),
    update: (
      id: string,
      body: {
        version: number;
        description?: string;
        amount?: number;
        categoryId?: string | null;
        accountId?: string | null;
        occurredAt?: string;
        notes?: string | null;
      },
    ) => request<Transaction>(`/transactions/${id}`, { method: "PATCH", body }),
    void: (id: string, reason: string, idempotencyKey = newIdempotencyKey()) =>
      request<Transaction>(`/transactions/${id}/void`, {
        method: "POST",
        body: { reason },
        idempotencyKey,
      }),
    export: async (params: TransactionExportParams = {}): Promise<TransactionExportResult> => {
      const format: TransactionExportFormat = params.format ?? "csv";
      const token = getToken();
      const headers: Record<string, string> = {
        Accept:
          format === "xlsx"
            ? "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet, application/json"
            : "text/csv, application/json",
      };
      if (token) headers.Authorization = `Bearer ${token}`;

      let response: Response;
      try {
        response = await fetch(
          `${BASE_URL}/transactions/export${query({
            format,
            period: params.period,
            type: params.type,
            categoryId: params.categoryId,
            accountId: params.accountId,
            q: params.q,
            from: params.from,
            to: params.to,
          })}`,
          {
            method: "GET",
            headers,
            cache: "no-store",
          },
        );
      } catch {
        throw new ApiError(
          "Tidak bisa terhubung ke server. Periksa koneksi lalu coba lagi.",
          0,
          "NETWORK_ERROR",
        );
      }

      if (!response.ok) {
        if (response.status === 401) handleUnauthorized(token);
        const text = await response.text();
        throw buildApiError(
          response.status,
          parseJsonSafe(text),
          "Ekspor gagal. Silakan coba lagi.",
        );
      }

      const blob = await response.blob();
      const disposition = response.headers.get("Content-Disposition") ?? "";
      const quoted = disposition.match(/filename="([^"]+)"/i);
      const bare = disposition.match(/filename=([^;\s]+)/i);
      const scope =
        params.type === "expense"
          ? "pengeluaran"
          : params.type === "income"
            ? "pemasukan"
            : params.type === "transfer"
              ? "transfer"
              : "transaksi";
      const filename = quoted?.[1] ?? bare?.[1] ?? `fisca-${scope}.${format}`;

      const rowHeader = response.headers.get("X-Export-Row-Count");
      const parsedRows = rowHeader !== null ? Number.parseInt(rowHeader, 10) : Number.NaN;

      return {
        blob,
        filename,
        rowCount: Number.isFinite(parsedRows) ? parsedRows : null,
        contentType: response.headers.get("Content-Type") ?? "",
      };
    },
  },

  analytics: {
    dashboard: (period?: string) =>
      request<Dashboard>(`/analytics/dashboard${query({ period })}`),
    summary: (period?: string) =>
      request<FinancialSummary>(`/analytics/financial-summary${query({ period })}`),
    largest: (params: { period?: string; type?: string; categoryId?: string; limit?: number } = {}) =>
      request<LargestTransactions>(`/analytics/largest-transactions${query(params)}`),
    unusual: (params: { period?: string; categoryId?: string } = {}) =>
      request<UnusualSpending>(`/analytics/unusual-spending${query(params)}`),
    comparison: (period?: string) =>
      request<SpendingComparison>(`/analytics/spending-comparison${query({ period })}`),
    cashFlow: (params: { period?: string; bucket?: string } = {}) =>
      request<CashFlow>(`/analytics/cash-flow${query(params)}`),
    cashFlowForecast: () => request<CashFlowForecast>("/analytics/cash-flow-forecast"),
    financialHealth: () => request<FinancialHealth>("/analytics/financial-health"),
    alerts: () => request<AlertsSummary>("/analytics/alerts"),
  },

  invoices: {
    list: (params: { direction?: string; status?: string; q?: string; limit?: number } = {}) =>
      request<Invoice[]>(`/invoices${query(params)}`),
    create: (body: CreateInvoicePayload) =>
      request<Invoice>("/invoices", { method: "POST", body }),
    get: (id: string) => request<Invoice>(`/invoices/${id}`),
    update: (id: string, body: UpdateInvoicePayload) =>
      request<Invoice>(`/invoices/${id}`, { method: "PATCH", body }),
    pay: (
      id: string,
      body: { version?: number; accountId?: string; categoryId?: string; paidAt?: string } = {},
      idempotencyKey = newIdempotencyKey(),
    ) =>
      request<PayInvoiceResult>(`/invoices/${id}/pay`, {
        method: "POST",
        body,
        idempotencyKey,
      }),
    archive: (id: string) =>
      request<{ archived: boolean }>(`/invoices/${id}`, { method: "DELETE" }),
  },

  budgets: {
    list: () => request<Budget[]>("/budgets"),
    create: (body: {
      period?: string;
      overallLimit: number;
      allocations?: { categoryId: string; limitAmount: number }[];
    }) => request<Budget>("/budgets", { method: "POST", body }),
    get: (id: string) => request<Budget>(`/budgets/${id}`),
    update: (
      id: string,
      body: {
        version: number;
        overallLimit?: number;
        allocations?: { categoryId: string; limitAmount: number }[];
      },
    ) => request<Budget>(`/budgets/${id}`, { method: "PATCH", body }),
    status: (id: string) => request<Budget>(`/budgets/${id}/status`),
  },

  proposals: {
    list: (status?: string) =>
      request<BudgetProposal[]>(`/budget-proposals${query({ status })}`),
    create: (body: {
      budgetId: string;
      changes: {
        overallLimit?: number;
        allocations?: { categoryId: string; limitAmount: number }[];
      };
      rationale?: string;
    }) => request<BudgetProposal>("/budget-proposals", { method: "POST", body }),
    approve: (id: string, baseVersion?: number, idempotencyKey = newIdempotencyKey()) =>
      request<Budget>(`/budget-proposals/${id}/approve`, {
        method: "POST",
        body: baseVersion ? { baseVersion } : {},
        idempotencyKey,
      }),
    reject: (id: string) =>
      request<BudgetProposal>(`/budget-proposals/${id}/reject`, { method: "POST" }),
  },

  savings: {
    list: () => request<SavingsGoal[]>("/savings-goals"),
    create: (body: {
      name: string;
      targetAmount: number;
      deadline: string;
      accountId: string;
    }) => request<SavingsGoal>("/savings-goals", { method: "POST", body }),
    get: (id: string, monthly?: number) =>
      request<SavingsGoal>(`/savings-goals/${id}${query({ monthly })}`),
    update: (
      id: string,
      body: {
        version: number;
        name?: string;
        targetAmount?: number;
        deadline?: string;
        accountId?: string;
      },
    ) => request<SavingsGoal>(`/savings-goals/${id}`, { method: "PATCH", body }),
    archive: (id: string) =>
      request<{ archived: boolean }>(`/savings-goals/${id}`, { method: "DELETE" }),
    advisor: (price: number) =>
      request<PurchaseAdvisor>(`/purchase-advisor${query({ price })}`),
  },

  assistant: {
    send: (body: { text: string; conversationId?: string; source?: "text" | "voice" }) =>
      request<AssistantReply>("/assistant/messages", { method: "POST", body }),
    conversations: (limit = 20) =>
      request<Conversation[]>(`/assistant/conversations${query({ limit })}`),
    conversation: (id: string) =>
      request<AssistantMessage[]>(`/assistant/conversations/${id}`),
    deleteConversation: (id: string) =>
      request<{ deleted: boolean }>(`/assistant/conversations/${id}`, { method: "DELETE" }),
  },

  speech: {
    transcribe: async (audio: Blob, filename = "rekaman.webm") => {
      const token = getToken();
      const form = new FormData();
      form.append("audio", audio, filename);
      let response: Response;
      try {
        response = await fetch(`${BASE_URL}/speech/transcriptions`, {
          method: "POST",
          headers: token ? { Authorization: `Bearer ${token}` } : undefined,
          body: form,
        });
      } catch {
        throw new ApiError("Tidak bisa terhubung ke server.", 0, "NETWORK_ERROR");
      }
      const text = await response.text();
      const payload = parseJsonSafe(text);
      if (!response.ok) {
        if (response.status === 401) handleUnauthorized(token);
        throw buildApiError(response.status, payload, "Transkripsi gagal.");
      }
      const data =
        typeof payload === "object" && payload !== null && !Array.isArray(payload)
          ? (payload as { data?: { transcript: string; durationMs: number } }).data
          : undefined;
      return (data ?? { transcript: "", durationMs: 0 }) as {
        transcript: string;
        durationMs: number;
      };
    },
  },
};
