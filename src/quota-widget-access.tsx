import { useEffect, useMemo, useState } from "react";
import type { PublicConnection } from "./types.ts";
import { api } from "./api.ts";
import { CopyButton, ErrorMessage } from "./ui.tsx";
import { Button } from "@/components/ui/button";

interface WindowSelection {
  connectionId: string;
  accountId: string;
  label: string;
}

const selectionKey = (selection: WindowSelection) =>
  `${selection.connectionId}|${selection.accountId}|${selection.label}`;

export function ProviderQuotaWidgetAccess({
  connections,
}: {
  connections: PublicConnection[];
}) {
  const windows = useMemo(
    () =>
      connections.flatMap((connection) =>
        connection.accounts.flatMap((account) =>
          account.quotas
            .filter((quota) => quota.remaining != null && quota.resetsAt)
            .map((quota) => ({
              connectionId: connection.id,
              accountId: account.id,
              accountName: account.name,
              label: quota.label,
              provider: connection.provider,
              remaining: quota.remaining,
              resetsAt: quota.resetsAt,
            })),
        ),
      ),
    [connections],
  );
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [active, setActive] = useState(false);
  const [loading, setLoading] = useState(true);
  const [link, setLink] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let current = true;
    api<{ active: boolean; windows: WindowSelection[] }>("/quota-widget")
      .then((value) => {
        if (!current) return;
        setActive(value.active);
        setSelected(new Set(value.windows.map(selectionKey)));
      })
      .catch((requestError) => {
        if (current) setError((requestError as Error).message);
      })
      .finally(() => {
        if (current) setLoading(false);
      });
    return () => {
      current = false;
    };
  }, []);

  async function save() {
    const chosen = windows.filter((window) => selected.has(selectionKey(window)));
    if (!chosen.length) {
      setError("Select at least one provider quota window.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const result = await api<{ path: string }>("/quota-widget", "POST", {
        windows: chosen.map(({ connectionId, accountId, label }) => ({
          connectionId,
          accountId,
          label,
        })),
      });
      setActive(true);
      setLink(new URL(result.path, window.location.origin).toString());
    } catch (requestError) {
      setError((requestError as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function revoke() {
    setBusy(true);
    setError("");
    try {
      await api("/quota-widget", "DELETE");
      setActive(false);
      setLink("");
    } catch (requestError) {
      setError((requestError as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <section aria-label="Provider quota widget" className="rounded-xl border p-4">
      <div className="mb-3">
        <h2 className="font-medium">Provider quota widget</h2>
        <p className="mt-1 text-xs text-muted-foreground">
          Share only selected provider quota windows. The public widget hides account names, credentials, and client-key details.
        </p>
      </div>
      {windows.length ? (
        <div className="mb-4 grid gap-2 sm:grid-cols-2">
          {windows.map((window) => {
            const key = selectionKey(window);
            return (
              <label key={key} className="flex min-w-0 items-start gap-2 rounded-md border px-3 py-2 text-sm">
                <input
                  type="checkbox"
                  checked={selected.has(key)}
                  disabled={loading || busy}
                  onChange={(event) => {
                    setSelected((current) => {
                      const next = new Set(current);
                      if (event.target.checked) next.add(key);
                      else next.delete(key);
                      return next;
                    });
                  }}
                />
                <span className="min-w-0">
                  <span className="block font-medium">{window.provider} · {window.label}</span>
                  <span className="text-xs text-muted-foreground">
                    {window.accountName} · {window.remaining?.toLocaleString()}% remaining · reset {new Date(window.resetsAt!).toLocaleString()}
                  </span>
                </span>
              </label>
            );
          })}
        </div>
      ) : (
        <p className="mb-4 text-sm text-muted-foreground">No provider quota windows are currently available to share.</p>
      )}
      {link && (
        <div className="mb-3 flex flex-wrap items-center gap-2">
          <input aria-label="Provider quota widget link" readOnly value={link} onFocus={(event) => event.target.select()} className="h-9 min-w-0 flex-1 rounded-md border bg-background px-3 text-sm" />
          <CopyButton value={link} label="Copy widget link" onError={setError} />
        </div>
      )}
      {active && !link && <p className="mb-3 text-xs text-muted-foreground">A widget link is active. Regenerate it to receive a new link; the old one will stop working.</p>}
      <div className="flex gap-2">
        <Button size="sm" disabled={loading || busy || !windows.length} onClick={() => void save()}>
          {busy ? "Saving…" : active ? "Regenerate widget link" : "Create widget link"}
        </Button>
        {active && <Button size="sm" variant="outline" disabled={busy} onClick={() => void revoke()}>Revoke link</Button>}
      </div>
      {error && <div className="mt-3"><ErrorMessage>{error}</ErrorMessage></div>}
    </section>
  );
}
