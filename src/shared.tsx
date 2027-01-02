import { useEffect, useState } from "react";
import { useLocation, useParams } from "react-router";
import { KeyBudget } from "./keys.tsx";
import { UsageMetrics } from "./metrics.tsx";
import type { Budget, BudgetPeriod, DailyUsage, PeriodUsage } from "./types.ts";
import { ErrorMessage } from "./ui.tsx";
import { Badge } from "@/components/ui/badge";

interface Shared {
  name: string;
  enabled: boolean;
  budget: Budget | null;
  recent: Record<BudgetPeriod, PeriodUsage>;
  daily: Record<string, DailyUsage>;
  hourly: Record<string, DailyUsage>;
}

// The page behind a key's usage link. The secret stays in the URL fragment, so
// it is never part of a page request or a server log.
export function SharedUsage() {
  const { keyId = "" } = useParams();
  const { hash } = useLocation();
  const [usage, setUsage] = useState<Shared>();
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    const load = async () => {
      try {
        const response = await fetch(
          `/api/shared/${encodeURIComponent(keyId)}`,
          { headers: { authorization: `Bearer ${hash.slice(1)}` } },
        );
        const body = await response.json();
        if (!current) return;
        if (response.ok) setUsage(body);
        else if (response.status === 401) setUsage(undefined);
        setError(response.ok ? "" : body.error.message);
      } catch {
        if (current) setError("Could not load the usage. Trying again soon.");
      }
    };
    void load();
    const timer = setInterval(() => void load(), 30000);
    return () => {
      current = false;
      clearInterval(timer);
    };
  }, [keyId, hash]);
  return (
    <main className="mx-auto flex w-full max-w-5xl flex-col gap-6 px-4 py-6 sm:px-7 sm:py-8">
      {error && <ErrorMessage>{error}</ErrorMessage>}
      {usage && (
        <>
          <header className="flex flex-wrap items-center gap-3">
            <h1 className="font-heading text-3xl font-bold tracking-tight wrap-anywhere">
              {usage.name}
            </h1>
            {!usage.enabled && <Badge variant="secondary">Paused</Badge>}
          </header>
          {usage.budget && (
            <KeyBudget
              budget={usage.budget}
              used={usage.recent[usage.budget.period]}
            />
          )}
          <UsageMetrics
            daily={usage.daily}
            hourly={usage.hourly}
            connections={[]}
            resets={false}
          />
        </>
      )}
    </main>
  );
}
