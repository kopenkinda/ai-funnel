import { useEffect, useState } from "react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import { providerNames, type Provider } from "./types.ts";

interface QuotaItem {
  provider: Provider;
  quota: string;
  remaining: number | null;
  resetsAt: string | null;
  freshAt?: string;
  stale: boolean;
}

export default function ProviderQuotaWidget() {
  const [token, setToken] = useState(() => window.location.hash.slice(1));
  const [items, setItems] = useState<QuotaItem[]>([]);
  const [updatedAt, setUpdatedAt] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    function changeLink() {
      setItems([]);
      setUpdatedAt("");
      setError("");
      setToken(window.location.hash.slice(1));
    }
    window.addEventListener("hashchange", changeLink);
    return () => window.removeEventListener("hashchange", changeLink);
  }, []);

  useEffect(() => {
    let current = true;
    const controller = new AbortController();
    let timer: number;
    async function refresh() {
      try {
        const response = await fetch("/widget/quota/data", {
          headers: { authorization: `Bearer ${token}` },
          cache: "no-store",
          signal: controller.signal,
        });
        const body = await response.json();
        if (!response.ok) throw new Error(body?.error?.message ?? "Widget link is invalid or revoked.");
        if (current) {
          setItems(body.quotas ?? []);
          setUpdatedAt(body.generatedAt ?? "");
          setError("");
        }
      } catch (requestError) {
        if (current) {
          setItems([]);
          setUpdatedAt("");
          setError((requestError as Error).message);
        }
      }
      if (current) timer = window.setTimeout(refresh, 60_000);
    }
    void refresh();
    return () => {
      current = false;
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [token]);

  return (
    <main className="mx-auto flex min-h-svh w-full max-w-3xl flex-col gap-4 px-4 py-6 sm:px-6">
      <header>
        <p className="text-xs font-semibold uppercase tracking-[0.18em] text-muted-foreground">AI Funnel · Read-only</p>
        <h1 className="mt-1 font-heading text-2xl font-semibold">Provider quotas</h1>
        {updatedAt && <p className="mt-1 text-xs text-muted-foreground">Updated {new Date(updatedAt).toLocaleString()}</p>}
      </header>
      {error ? (
        <Alert variant="destructive"><AlertDescription>{error}</AlertDescription></Alert>
      ) : items.length ? (
        <div className="grid gap-3 sm:grid-cols-2">
          {items.map((item, index) => (
            <Card key={`${item.provider}-${item.quota}-${index}`}>
              <CardHeader className="pb-2">
                <CardTitle className="text-base">{providerNames[item.provider]} · {item.quota}</CardTitle>
              </CardHeader>
              <CardContent className="space-y-3">
                <div className="flex items-baseline justify-between gap-2">
                  <strong className="font-heading text-3xl tabular-nums">
                    {item.remaining == null ? "Unknown" : `${Math.round(item.remaining)}%`}
                  </strong>
                  {item.stale && <span className="text-xs text-warning">Stale data</span>}
                </div>
                {item.remaining != null && <Progress aria-label={`${item.quota} remaining`} value={item.remaining} />}
                <div className="flex flex-wrap justify-between gap-2 text-xs text-muted-foreground">
                  <span>Remaining allowance</span>
                  <span>{item.resetsAt ? `Resets ${new Date(item.resetsAt).toLocaleString()}` : "Reset time unknown"}</span>
                </div>
                <p className="text-xs text-muted-foreground">
                  {item.freshAt ? `Data as of ${new Date(item.freshAt).toLocaleString()}` : "Freshness unknown"}
                </p>
              </CardContent>
            </Card>
          ))}
        </div>
      ) : (
        <p className="rounded-lg border p-4 text-sm text-muted-foreground">No selected provider quota windows are available.</p>
      )}
      <footer className="mt-auto pt-4 text-xs text-muted-foreground">Provider-reported quota only. Client-key limits do not increase provider capacity.</footer>
    </main>
  );
}
