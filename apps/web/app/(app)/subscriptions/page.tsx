import type { Metadata } from "next";
import { SubscriptionsView } from "@/components/views/subscriptions-view";

export const metadata: Metadata = { title: "Langganan" };
export default function SubscriptionsPage() { return <SubscriptionsView />; }
