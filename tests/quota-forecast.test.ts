import assert from "node:assert/strict";
import test from "node:test";
import { keyDemand, keyRemaining } from "../src/quota-forecast.ts";
import type { PublicKey } from "../src/types.ts";

test("a shared USD cap stops forecast token demand until renewal", () => {
  const hour = 3_600_000;
  const client = {
    quotaPace: { codex: { tokens: 100, costUSD: 2, requests: 1 } },
    quotas: [
      {
        id: "daily_cost_limit",
        unit: "usd_micros",
        limit: 4_000_000,
        remaining: 1_000_000,
        resetsAt: 7200,
      },
    ],
  } as PublicKey;
  const demand = keyDemand([client], "codex", 1);
  assert.equal(demand(0, hour), 0.5);
  assert.equal(demand(hour, 2 * hour), 0);
  assert.equal(demand(2 * hour, 3 * hour), 1);
});

test("unresolved budgets never become a guessed balance", () => {
  assert.equal(
    keyRemaining({
      id: "daily_token_limit",
      limit: 100,
      used: 1,
      remaining: null,
    }),
    null,
  );
  assert.equal(
    keyRemaining({
      id: "daily_token_limit",
      limit: 100,
      used: 1,
      unresolved: true,
    }),
    null,
  );
  assert.equal(
    keyRemaining({
      id: "daily_token_limit",
      limit: 100,
      used: 90,
      reserved: 10,
    }),
    0,
  );
});
