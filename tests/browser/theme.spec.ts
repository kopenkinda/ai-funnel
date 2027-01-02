import { expect, test } from "@playwright/test";

test("the saved theme applies before the app loads", async ({ page }) => {
  await page.addInitScript(() =>
    localStorage.setItem("ai-funnel-theme", "dark"),
  );
  await page.route("**/assets/*.js", (route) => route.abort());
  await page.goto("/");
  await expect(page.locator("html")).toHaveClass("dark");
  // Native controls, such as the date picker's icon, follow this.
  await expect(page.locator("html")).toHaveCSS("color-scheme", "dark");
});
