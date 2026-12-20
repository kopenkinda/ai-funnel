import { expect, test } from "@playwright/test";

test("provider quota widget exposes only selected quota data", async ({ page }) => {
  await page.route("**/widget/quota/data", async (route) => {
    expect(route.request().headers().authorization).toBe("Bearer sw-browser-fixture-secret");
    await route.fulfill({
      json: {
        generatedAt: "2026-12-20T12:00:00Z",
        quotas: [
          {
            provider: "codex",
            quota: "Primary 7d",
            remaining: 42.5,
            resetsAt: "2026-12-21T00:00:00Z",
            freshAt: "2026-12-20T11:59:00Z",
            stale: false,
          },
        ],
      },
    });
  });
  await page.goto("/widget/quota#sw-browser-fixture-secret");
  await expect(page.getByRole("heading", { name: "Provider quotas" })).toBeVisible();
  await expect(page.getByText("Codex · Primary 7d")).toBeVisible();
  await expect(page.getByText("43%")).toBeVisible();
  await expect(page.getByText(/Resets/)).toBeVisible();
  await expect(page.getByText(/Client-key limits do not increase provider capacity/)).toBeVisible();
  await expect(page.getByText("private-account-name")).toHaveCount(0);
  await page.goto("/quota-widget#sw-browser-fixture-secret");
  await expect(page.getByText("43%")).toBeVisible();
});
