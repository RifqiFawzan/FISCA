import { Skeleton } from "@/components/ui/feedback";

/**
 * Skeleton rute Beranda. Tampil selama navigasi setelah masuk, sebelum
 * HomeView sempat merender skeleton datanya sendiri. Bentuknya mengikuti
 * susunan HomeView supaya transisi tidak melompat.
 */
export default function HomeLoading() {
  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <Skeleton className="h-4 w-28" />
        <Skeleton className="h-8 w-64 max-w-full" />
      </div>
      <Skeleton className="h-44" />
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Skeleton className="h-40" />
        <Skeleton className="h-40" />
      </div>
      <Skeleton className="h-56" />
    </div>
  );
}
