import Link from "next/link";
import { Flame } from "lucide-react";

import type { BurnRate } from "@/lib/api";
import { formatDayMonth, formatIDR } from "@/lib/format";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Badge, Progress } from "@/components/ui/progress";

type BadgeTone = "neutral" | "income" | "warning" | "danger";
type ProgressTone = "primary" | "warning" | "danger";

const STATUS_META: Record<
  BurnRate["status"],
  { tone: BadgeTone; progress: ProgressTone; label: string }
> = {
  no_spend: { tone: "neutral", progress: "primary", label: "Belum ada pengeluaran" },
  safe: { tone: "income", progress: "primary", label: "Saldo aman" },
  tight: { tone: "warning", progress: "warning", label: "Perlu hemat" },
  deficit: { tone: "danger", progress: "danger", label: "Berisiko defisit" },
};

function formatCycleDate(ymd: string): string {
  return formatDayMonth(ymd.length === 10 ? `${ymd}T00:00:00` : ymd);
}

export function BurnRateCard({
  data,
  id,
  className,
  showCycleLink = true,
}: {
  data: BurnRate;
  id?: string;
  className?: string;
  showCycleLink?: boolean;
}) {
  const status = STATUS_META[data.status] ?? STATUS_META.safe;
  const elapsedRatio = data.totalDays > 0 ? data.daysElapsed / data.totalDays : 0;

  let depletionNote: string;
  if (data.daysUntilDepletion !== null && data.estimatedDepletionDate) {
    if (data.daysUntilDepletion === 0) {
      depletionNote = "Saldo aktif diperkirakan habis hari ini jika pola belanja berlanjut.";
    } else if (data.projectedEndBalance < 0) {
      depletionNote = `Diperkirakan habis ${formatCycleDate(data.estimatedDepletionDate)} (${data.daysUntilDepletion} hari lagi).`;
    } else {
      depletionNote = `Ketahanan saldo ${data.daysUntilDepletion} hari, cukup melewati ${formatCycleDate(data.nextPaydayDate)}.`;
    }
  } else {
    depletionNote = `Sisa ${data.daysRemaining} hari menuju siklus berikutnya (${formatCycleDate(data.nextPaydayDate)}).`;
  }

  return (
    <Card id={id} className={className}>
      <CardHeader
        title="Burn rate & saldo akhir"
        description={
          data.paydayDay > 1
            ? `${data.period.label} · Gajian tgl ${data.paydayDay} (${data.daysElapsed}/${data.totalDays} hari)`
            : `${data.period.label} (${data.daysElapsed}/${data.totalDays} hari)`
        }
        icon={<Flame className="size-5" aria-hidden />}
        action={
          showCycleLink ? (
            <Link
              href="/profile"
              className="inline-flex min-h-11 min-w-11 items-center justify-end text-xs font-semibold text-primary hover:underline"
            >
              Atur siklus
            </Link>
          ) : undefined
        }
      />
      <CardBody className="space-y-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <p className="text-xs font-medium text-muted">Estimasi saldo akhir siklus</p>
            <p
              className={`financial mt-1 text-xl font-bold sm:text-2xl ${
                data.projectedEndBalance < 0
                  ? "text-expense"
                  : data.projectedEndBalance > 0
                    ? "text-income"
                    : "text-foreground"
              }`}
            >
              {formatIDR(data.projectedEndBalance)}
            </p>
            <p className="mt-1 text-xs leading-5 text-muted">{depletionNote}</p>
          </div>
          <Badge tone={status.tone}>{status.label}</Badge>
        </div>

        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
            <span>Progres siklus</span>
            <span className="financial">
              {data.daysElapsed} dari {data.totalDays} hari · sisa {data.daysRemaining} hari
            </span>
          </div>
          <Progress
            value={elapsedRatio}
            tone={status.progress}
            label="Progres hari berjalan dalam siklus bulanan"
          />
        </div>

        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
          <div className="rounded-lg border border-line bg-surface-low px-3 py-2.5">
            <p className="text-[11px] font-medium text-muted">Rata-rata keluar / hari</p>
            <p className="financial mt-1 text-sm font-semibold text-foreground">
              {formatIDR(data.dailyBurnRate)}
            </p>
            <p className="financial mt-0.5 text-[11px] text-muted">
              Total {formatIDR(data.periodExpense)}
            </p>
          </div>
          <div className="rounded-lg border border-line bg-surface-low px-3 py-2.5">
            <p className="text-[11px] font-medium text-muted">Batas aman / hari</p>
            <p className="financial mt-1 text-sm font-semibold text-foreground">
              {formatIDR(data.safeDailySpend)}
            </p>
            <p className="mt-0.5 text-[11px] text-muted">
              {data.daysRemaining > 0
                ? `Untuk ${data.daysRemaining} hari tersisa`
                : "Hari terakhir siklus"}
            </p>
          </div>
          <div className="rounded-lg border border-line bg-surface-low px-3 py-2.5">
            <p className="text-[11px] font-medium text-muted">Saldo aktif saat ini</p>
            <p className="financial mt-1 text-sm font-semibold text-foreground">
              {formatIDR(data.currentBalance)}
            </p>
            <p className="financial mt-0.5 text-[11px] text-muted">
              {data.scheduledPayables > 0
                ? `Tagihan jatuh tempo ${formatIDR(data.scheduledPayables)}`
                : "Tanpa tagihan jatuh tempo"}
            </p>
          </div>
        </div>

        <p className="text-xs leading-5 text-muted">{data.basisNote}</p>
      </CardBody>
    </Card>
  );
}
