import { expect, test } from "@playwright/test";

test("slow dashboard load does not show empty usage or overlap polling", async ({
  page,
}) => {
  await page.clock.install();
  await page.route("**/api/session", (route) =>
    route.fulfill({ json: { authenticated: true } }),
  );
  let requests = 0;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route("**/api/state", async (route) => {
    requests++;
    if (requests === 1) {
      await gate;
      return route.fulfill({
        status: 503,
        json: { error: { message: "Temporarily unavailable" } },
      });
    }
    return route.fulfill({
      json: { connections: [], keys: [], requests: [], publicUrl: "" },
    });
  });
  await page.goto("/usage");
  await expect(page.getByText("Loading Usage…")).toBeVisible();
  await expect.poll(() => requests).toBe(1);
  await page.clock.fastForward(31000);
  await expect(page.getByText("No usage yet")).toHaveCount(0);
  await expect(page.getByText("Loading Usage…")).toBeVisible();
  expect(requests).toBe(1);
  release();
  await expect(page.getByText("Temporarily unavailable")).toBeVisible();
  await expect(page.getByText("No usage yet")).toHaveCount(0);
  await page.getByRole("button", { name: "Retry" }).click();
  await expect(page.getByText("No usage yet")).toBeVisible();
  expect(requests).toBe(2);
});
