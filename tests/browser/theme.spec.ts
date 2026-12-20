import { expect, test } from "@playwright/test";

test("saved dark theme is applied before the dashboard bundle loads", async ({
  page,
}) => {
  const policyErrors: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" && /Content Security Policy/.test(message.text())) {
      policyErrors.push(message.text());
    }
  });
  await page.addInitScript(() => {
    localStorage.setItem("ai-funnel-theme", "dark");
  });
  await page.route("**/assets/index-*.js", (route) => route.abort());
  await page.goto("/", { waitUntil: "domcontentloaded" });
  await expect
    .poll(() => page.evaluate(() => document.documentElement.classList.contains("dark")))
    .toBe(true);
  await expect
    .poll(() => page.evaluate(() => getComputedStyle(document.documentElement).colorScheme))
    .toBe("dark");
  expect(policyErrors).toEqual([]);
});
