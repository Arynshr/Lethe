import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

// Credentials come from the protected demo file; values are never logged or asserted on screen.
const DEMO = resolve(dirname(fileURLToPath(import.meta.url)), "../../.data/demo");
const creds = Object.fromEntries(
  readFileSync(resolve(DEMO, "credentials.env"), "utf8")
    .split("\n").filter((l) => l.includes("=")).map((l) => {
      const i = l.indexOf("=");
      return [l.slice(0, i), l.slice(i + 1).replace(/^'|'$/g, "").replace(/\\(.)/g, "$1")];
    }),
) as Record<string, string>;
const probe = JSON.parse(readFileSync(resolve(DEMO, "probe.json"), "utf8")) as { feature_indices: number[]; values: number[]; target_class: number };
const UUID_RE = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/;
const run = Date.now().toString(36);

async function signIn(page: Page, email: string, password: string) {
  await page.goto("/#/login");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page).toHaveURL(/#\/overview/);
}
async function signOut(page: Page) {
  await page.evaluate(() => { sessionStorage.clear(); window.dispatchEvent(new Event("lethe:session")); });
}
async function confirm(page: Page, name: string) {
  await page.getByRole("button", { name, exact: true }).click();
  await page.getByRole("button", { name: "Confirm", exact: true }).click();
}
const idOf = async (page: Page, label: string) => {
  const field = page.getByLabel(label);
  await expect.poll(() => field.inputValue()).toMatch(UUID_RE);
  return field.inputValue();
};

test("E4 exit: browser-only forget-repair lifecycle with SoD and sibling base_moved", async ({ page }) => {
  // 1. Operator: project -> SISA-free standard model (gradient/fisher are standard-mode strategies).
  await signIn(page, creds.OPERATOR_EMAIL, creds.OPERATOR_PASSWORD);
  await page.goto("/#/projects");
  await page.getByRole("textbox", { name: "Name" }).first().fill(`proj-${run}`);
  await page.getByRole("button", { name: "Create project" }).click();
  await expect(page.getByRole("cell", { name: `proj-${run}` })).toBeVisible();
  const modelCard = page.locator(".card", { has: page.getByRole("heading", { name: "New model" }) });
  await modelCard.getByLabel("Project").selectOption({ label: `proj-${run}` });
  await modelCard.getByLabel("Name").fill(`model-${run}`);
  await modelCard.getByLabel("Training mode").selectOption("standard");
  await modelCard.getByRole("button", { name: "Create model" }).click();
  await expect(page).toHaveURL(/#\/models\/[0-9a-f-]{36}/);
  const modelId = page.url().match(UUID_RE)![0];

  // 2. Dataset: create, upload Parquet, wait for server-derived validation.
  await page.goto("/#/data");
  const cards = page.locator(".card");
  await cards.nth(0).getByLabel("Project").selectOption({ label: `proj-${run}` });
  await cards.nth(0).getByText("Create a dataset").click();
  await cards.nth(0).getByLabel("Dataset name").fill(`ds-${run}`);
  await cards.nth(0).getByRole("button", { name: "Create", exact: true }).click();
  await cards.nth(0).getByText("Use a dataset ID").click();
  await idOf(page, "Dataset ID");
  await page.getByLabel("Parquet file").setInputFiles(resolve(DEMO, "backdoor.parquet"));
  await page.getByRole("button", { name: "Upload and validate" }).click();
  await cards.nth(1).getByText("Use a version ID").click();
  await idOf(page, "Dataset version ID");
  await expect(async () => {
    await page.getByRole("button", { name: "Refresh validation" }).click();
    await expect(page.locator(".kv .badge").first()).toHaveText(/valid/i, { timeout: 2_000 });
  }).toPass({ timeout: 120_000, intervals: [2_000] });

  // 3. Train (schema-driven parameters left at server defaults).
  await page.getByLabel("Model", { exact: true }).selectOption(modelId);
  await expect(page.getByRole("button", { name: "Start training" })).toBeEnabled();
  await page.getByRole("button", { name: "Start training" }).click();
  const jobLink = page.locator("button.link").first();
  await expect(jobLink).toBeVisible();
  await jobLink.click();
  await expect(page.getByText(/succeeded/i).first()).toBeVisible({ timeout: 180_000 });

  // 4. Baseline evidence, then an admin promotes the initial version.
  await signOut(page);
  await signIn(page, creds.ADMIN_A_EMAIL, creds.ADMIN_A_PASSWORD);
  await page.goto(`/#/models/${modelId}`);
  await page.getByRole("button", { name: "Baseline" }).first().click();
  await expect(page.getByText("baseline", { exact: true })).toBeVisible({ timeout: 180_000 });
  await confirm(page, "Promote");
  await expect(page.getByText(/current/i).first()).toBeVisible({ timeout: 30_000 });

  // 5. Admin A files a backdoor forget request from the ID file (count-only UI). Admin A is the requester,
  //    so the SoD negative in step 8 is a genuine self-approval attempt.
  await signOut(page);
  await signIn(page, creds.ADMIN_A_EMAIL, creds.ADMIN_A_PASSWORD);
  await page.goto("/#/repairs/new");
  await page.getByLabel("Project").selectOption({ label: `proj-${run}` });
  await page.getByLabel("Model", { exact: true }).selectOption(modelId);
  await page.getByLabel("Justification category").selectOption("backdoor");
  await page.getByLabel("Probe feature indices").fill(probe.feature_indices.join(","));
  await page.getByLabel("Probe values").fill(probe.values.join(","));
  await page.getByLabel("Target class").fill(String(probe.target_class));
  await page.getByLabel("Sample ID file").setInputFiles(resolve(DEMO, "poison-ids.txt"));
  await expect(page.getByText(/IDs loaded/).first()).toBeVisible();
  const poisonIds = readFileSync(resolve(DEMO, "poison-ids.txt"), "utf8").split("\n").filter(Boolean);
  expect(await page.content()).not.toContain(poisonIds[0]!); // IDs never rendered (SEC-DATA-10)
  await page.getByLabel("Required guarantee").selectOption("any");
  await page.getByRole("button", { name: "Submit request" }).click();
  await expect(page).toHaveURL(/#\/repairs\/[0-9a-f-]{36}/);
  const rootPath = new URL(page.url()).hash;

  // 6. Pre-check -> candidate reaches pending_approval with evidence.
  await expect(page.locator(".head .badge")).toHaveText("pending approval", { timeout: 10 * 60_000 });
  await expect(page.getByText("Decision evidence")).toBeVisible();
  await expect(page.getByText(/influence_detected|inconclusive/).first()).toBeVisible();
  await expect(page.getByText("Requires GPU — unavailable on CPU").first()).toBeVisible();

  // 7. Second attempt with a distinct bounded Fisher seed (sibling candidate).
  const strategySelect = page.getByLabel("Eligible strategy");
  const options = await strategySelect.locator("option").allTextContents();
  const fisher = options.find((o) => /fisher_diag/.test(o));
  expect(fisher, "Fisher diagonal must be eligible for the standard model").toBeTruthy();
  await strategySelect.selectOption({ label: fisher! });
  await page.getByLabel("seed", { exact: true }).fill("8");
  const siblingCreated = page.waitForResponse((r) => /\/v1\/repair-requests$/.test(r.url()) && r.request().method() === "POST");
  await page.getByRole("button", { name: "Create attempt" }).click();
  expect((await siblingCreated).status()).toBe(202);
  await expect(page).toHaveURL(/#\/repairs\/[0-9a-f-]{36}/);
  await expect.poll(() => new URL(page.url()).hash).not.toBe(rootPath);
  const attemptPath = new URL(page.url()).hash;
  await expect(page.locator(".head .badge")).toHaveText("pending approval", { timeout: 10 * 60_000 });

  // 8. SoD negative: the requester (Admin A) tries to approve and the server refuses (4xx), status unchanged.
  await page.goto(`/${rootPath}`);
  const refused = page.waitForResponse((r) => /\/approve$/.test(r.url()) && r.request().method() === "POST");
  await confirm(page, "Approve");
  expect((await refused).status()).toBeGreaterThanOrEqual(400);
  await expect(page.getByText(/pending approval/i).first()).toBeVisible();

  // 9. A different admin approves attempt 1; the sibling then fails base_moved.
  await signOut(page);
  await signIn(page, creds.ADMIN_B_EMAIL, creds.ADMIN_B_PASSWORD);
  await page.goto(`/${rootPath}`);
  await confirm(page, "Approve");
  await expect(page.getByText(/completed/i).first()).toBeVisible({ timeout: 30_000 });
  await page.goto(`/${attemptPath}`);
  const moved = page.waitForResponse((r) => /\/approve$/.test(r.url()) && r.request().method() === "POST");
  await confirm(page, "Approve");
  expect((await moved).status()).toBe(409);
  await expect(page.getByText(/base_moved/)).toBeVisible();

  // 10. Audit shows the promotion; wording lint on the visible page.
  await page.goto("/#/audit");
  await expect(page.getByText("forget_applied").first()).toBeVisible();
  const body = (await page.locator("body").innerText()).toLowerCase();
  for (const banned of ["erased", "compliant"]) expect(body).not.toContain(banned);
});
