import { expect, test } from "@playwright/test";

test("quota management places the provider widget below the chart without listing keys", async ({ page }) => {
  const now = Date.now();
  const connection = {
    id: "codex-connection",
    provider: "codex",
    name: "Codex",
    enabled: true,
    createdAt: new Date(now - 86_400_000).toISOString(),
    syncedAt: new Date(now).toISOString(),
    error: null,
    hasApiKey: false,
    hasManagementAccess: true,
    models: [],
    archivedAccounts: [],
    accounts: [
      {
        id: "quota-account-id",
        name: "Private account name",
        email: "private@example.test",
        plan: "Pro",
        status: "healthy",
        quotas: [
          {
            label: "Primary 7d",
            remaining: 63,
            resetsAt: new Date(now + 86_400_000).toISOString(),
          },
        ],
      },
    ],
  };
  const clientKey = {
    id: "key-one",
    name: "Team key",
    prefix: "sk-test",
    enabled: true,
    expiresAt: null,
    dailyLimit: null,
    dailyTokenLimit: 1_000_000,
    dailyCostLimitUSD: 100,
    grants: [{ connectionId: connection.id, accountIds: ["quota-account-id"], models: null }],
    imported: false,
    createdAt: new Date(now - 86_400_000).toISOString(),
    lastUsedAt: null,
    requestsToday: 0,
    quotas: [
      { id: "daily_token_limit", unit: "tokens", used: 200_000, reserved: 0, limit: 1_000_000, resetsAt: Math.floor((now + 86_400_000) / 1000) },
      { id: "daily_cost_limit", unit: "usd_micros", used: 10_000_000, reserved: 0, limit: 100_000_000, resetsAt: Math.floor((now + 86_400_000) / 1000) },
    ],
  };
  let postedWindows: unknown;
  await page.route("**/api/**", async (route) => {
    const url = new URL(route.request().url());
    if (url.pathname === "/api/session") return route.fulfill({ json: { authenticated: true } });
    if (url.pathname === "/api/state")
      return route.fulfill({
        json: {
          connections: [connection],
          keys: [clientKey, { ...clientKey, id: "paused", name: "Paused key", enabled: false },
            { ...clientKey, id: "unrelated", name: "Other account", grants: [{ connectionId: connection.id, accountIds: ["other"], models: null }] }],
          requests: [],
          publicUrl: "http://127.0.0.1:4319",
          daily: {},
          hourly: {},
          keyUsage: {},
          accountUsage: {},
          settings: {},
        },
      });
    if (url.pathname === "/api/quota-history")
      return route.fulfill({
        json: {
          "quota-account-id": {
            label: "Primary 7d",
            points: [[Math.floor((now - 7_200_000) / 1000), 78], [Math.floor(now / 1000), 63]],
          },
        },
      });
    if (url.pathname === "/api/quota-widget" && route.request().method() === "GET")
      return route.fulfill({ json: { active: false, windows: [] } });
    if (url.pathname === "/api/quota-widget" && route.request().method() === "POST") {
      postedWindows = route.request().postDataJSON().windows;
      return route.fulfill({ status: 201, json: { path: "/widget/quota#sw-browser-secret" } });
    }
    return route.fulfill({ json: {} });
  });

  await page.goto("/quota");
  await expect(page.getByRole("heading", { name: "Quota management" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Codex quota pool" })).toBeVisible();
  await expect(page.getByText(/Keys with access|Team key/)).toHaveCount(0);
  await expect(page.locator('[aria-label="Codex quota pool"] ~ [aria-label="Provider quota widget"]')).toBeVisible();
  await expect(page.getByText("Private account name")).toBeVisible();
  await page.getByRole("checkbox").check();
  await page.getByRole("button", { name: "Create widget link" }).click();
  await expect(page.getByLabel("Provider quota widget link")).toHaveValue(/\/widget\/quota#sw-browser-secret/);
  expect(postedWindows).toEqual([
    { connectionId: "codex-connection", accountId: "quota-account-id", label: "Primary 7d" },
  ]);
});
