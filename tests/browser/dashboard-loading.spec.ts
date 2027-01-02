import { expect, test } from "@playwright/test";

test("a slow or failed load is not shown as an empty dashboard", async ({
  page,
}) => {
  await page.clock.install();
  await page.route("**/api/session", (route) =>
    route.fulfill({ json: { authenticated: true } }),
  );
  let requests = 0;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => (release = resolve));
  await page.route("**/api/state", async (route) => {
    requests++;
    if (requests === 1) {
      await gate;
      await route.fulfill({
        status: 503,
        json: { error: { message: "Temporarily unavailable" } },
      });
    } else
      await route.fulfill({
        json: { connections: [], keys: [], requests: [], publicUrl: "" },
      });
  });
  await page.goto("/usage");
  await expect.poll(() => requests).toBe(1);
  await expect(page.getByLabel("Loading dashboard")).toBeVisible();
  // The next poll waits for the one still running.
  await page.clock.fastForward(31000);
  await expect(page.getByLabel("Loading dashboard")).toBeVisible();
  expect(requests).toBe(1);
  release();
  await expect(page.getByText("Temporarily unavailable")).toBeVisible();
  await expect(page.getByText("No usage yet")).toHaveCount(0);
  await page.getByRole("button", { name: "Retry" }).click();
  await expect(page.getByText("No usage yet")).toBeVisible();
  // A later failed poll keeps the data, and the next good one clears the error.
  await page.route("**/api/state", (route) => route.abort(), { times: 1 });
  await page.clock.fastForward(31000);
  await expect(page.getByText("Failed to fetch")).toBeVisible();
  await expect(page.getByText("No usage yet")).toBeVisible();
  await page.clock.fastForward(31000);
  await expect(page.getByText("Failed to fetch")).toHaveCount(0);
});
