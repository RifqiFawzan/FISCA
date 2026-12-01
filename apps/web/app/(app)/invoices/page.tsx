import type { Metadata } from "next";

import { InvoicesView } from "@/components/views/invoices-view";

export const metadata: Metadata = { title: "Tagihan & Invoice" };

export default function InvoicesPage() {
  return <InvoicesView />;
}
