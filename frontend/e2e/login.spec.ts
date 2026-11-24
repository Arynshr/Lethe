import { expect, test } from "@playwright/test";

test("sign-in screen is operable", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Lethe" })).toBeVisible();
  await expect(page.getByLabel("Email")).toBeVisible();
  await expect(page.getByLabel("Password")).toBeVisible();
});
