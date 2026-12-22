import type { Provider, PublicKey } from "./types.ts";

type Limit = NonNullable<PublicKey["quotas"]>[number];

export function keyRemaining(limit: Limit) {
  if (limit.unresolved || limit.remaining === null) return null;
  if (limit.remaining !== undefined) return limit.remaining;
  if (limit.limit == null || limit.used == null) return null;
  return Math.max(0, limit.limit - limit.used - (limit.reserved ?? 0));
}

export function keyDemand(
  keys: PublicKey[],
  provider: Provider,
  usage: number,
) {
  const clients = keys.map((key) => {
    const pace = key.quotaPace?.[provider];
    const budgets = (key.quotas ?? []).map((limit) => ({
      limit,
      remaining: keyRemaining(limit),
      reset: (limit.resetsAt ?? Infinity) * 1000,
      hourly:
        usage *
        (limit.unit === "requests"
          ? (pace?.requests ?? 0)
          : limit.unit === "usd_micros"
            ? (pace?.costUSD ?? 0) * 1_000_000
            : (pace?.tokens ?? 0)),
    }));
    return {
      budgets,
      weight: pace?.tokens ?? 0,
      expires: key.expiresAt ? Date.parse(key.expiresAt) : Infinity,
    };
  });
  const total = clients.reduce((sum, client) => sum + client.weight, 0);
  return (start: number, end: number) => {
    if (!clients.length) return 1;
    let demand = 0;
    for (const { budgets, weight, expires } of clients) {
      let hours = Math.max(0, Math.min(end, expires) - start) / 3_600_000;
      for (const budget of budgets) {
        while (budget.reset <= start) {
          budget.remaining = budget.limit.limit ?? null;
          const next = new Date(budget.reset);
          if (budget.limit.id.startsWith("monthly"))
            next.setUTCMonth(next.getUTCMonth() + 1, 1);
          else
            next.setUTCDate(
              next.getUTCDate() +
                (budget.limit.id.startsWith("weekly") ? 7 : 1),
            );
          budget.reset = next.getTime();
        }
        if (budget.remaining === null || budget.remaining === 0) hours = 0;
        else if (budget.hourly > 0)
          hours = Math.min(hours, budget.remaining / budget.hourly);
      }
      for (const budget of budgets) {
        if (budget.remaining !== null)
          budget.remaining = Math.max(
            0,
            budget.remaining - hours * budget.hourly,
          );
      }
      demand += (total ? weight : 1) * hours;
    }
    return (demand * 3_600_000) / ((total || clients.length) * (end - start));
  };
}
