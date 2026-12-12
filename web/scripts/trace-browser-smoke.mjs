import { chromium } from "playwright-core";

const baseURL = process.env.DUCKPARQ_URL;
const password = process.env.DUCKPARQ_ADMIN_PASSWORD;
const traceID = process.env.TRACE_ID;
const rootService = process.env.TRACE_ROOT_SERVICE;
const childService = process.env.TRACE_CHILD_SERVICE;
const childOperation = process.env.TRACE_CHILD_OPERATION;
const executablePath = process.env.CHROMIUM_EXECUTABLE || "/snap/bin/chromium";

for (const [name, value] of Object.entries({
  DUCKPARQ_URL: baseURL,
  DUCKPARQ_ADMIN_PASSWORD: password,
  TRACE_ID: traceID,
  TRACE_ROOT_SERVICE: rootService,
  TRACE_CHILD_SERVICE: childService,
  TRACE_CHILD_OPERATION: childOperation,
})) {
  if (!value) throw new Error(`${name} is required for the trace browser smoke`);
}

async function main() {
  const browser = await chromium.launch({
    executablePath,
    headless: true,
    args: ["--no-sandbox"],
  });
  const context = await browser.newContext({
    viewport: { width: 1440, height: 1000 },
  });
  await context.grantPermissions(["clipboard-read", "clipboard-write"], {
    origin: baseURL,
  });
  const page = await context.newPage();
  const pageErrors = [];
  page.on("pageerror", (error) => pageErrors.push(error.message));

  const searchURL = new URL("/traces", baseURL);
  searchURL.search = new URLSearchParams({
    service: childService,
    range: "24h",
  }).toString();

  try {
    await page.goto(searchURL.toString(), { waitUntil: "domcontentloaded" });
    const passwordInput = page.getByLabel("Admin Password");
    await passwordInput.waitFor({ state: "visible", timeout: 30_000 });
    await passwordInput.fill(password);
    await page.getByRole("button", { name: "Sign in", exact: true }).click();

    const rootResult = page.getByRole("button", {
      name: `Open Root trace ${traceID}`,
      exact: true,
    });
    await rootResult.waitFor({ state: "visible", timeout: 30_000 });
    const idResult = page.getByRole("button", {
      name: `Open trace ${traceID}`,
      exact: true,
    });
    await idResult.waitFor({ state: "visible", timeout: 30_000 });
    await rootResult.click();
    await page.getByRole("heading", { name: traceID, exact: true }).waitFor();
    await page.getByRole("listbox", {
      name: "Trace spans. Use Up and Down arrows to select a span.",
    }).waitFor();

    const failedChild = page.getByRole("option", {
      name: new RegExp(`${escapeRegExp(childOperation)}, ${escapeRegExp(childService)}, .*ERROR$`),
    });
    await failedChild.waitFor({ state: "visible" });
    await failedChild.click();

    const inspector = page.locator(`[aria-label="Span inspector: ${childOperation}"]`);
    await inspector.waitFor({ state: "visible" });
    const inspectorText = await inspector.innerText();
    for (const expected of [
      childService,
      "ERROR",
      "gateway rejected payment",
      "exception",
      "GatewayRejected",
      "PARENT SPAN ID",
    ]) {
      if (!inspectorText.includes(expected)) {
        throw new Error(`span inspector is missing ${JSON.stringify(expected)}:\n${inspectorText}`);
      }
    }
    if (!(await failedChild.getAttribute("aria-selected"))?.match(/^true$/)) {
      throw new Error("failed child span did not become selected");
    }

    const sharedURL = page.url();
    if (new URL(sharedURL).searchParams.get("trace_id") !== traceID) {
      throw new Error(`shared trace URL does not contain ${traceID}: ${sharedURL}`);
    }
    await page.getByRole("button", { name: "Share", exact: true }).click();
    await page.getByRole("button", { name: "Link copied", exact: true }).waitFor();
    const copiedURL = await page.evaluate(() => navigator.clipboard.readText());
    if (copiedURL !== sharedURL) {
      throw new Error(`Share copied ${copiedURL}, expected ${sharedURL}`);
    }

    await page.reload({ waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: traceID, exact: true }).waitFor();
    await failedChild.waitFor({ state: "visible" });
    await page.getByRole("button", { name: "Refresh", exact: true }).click();
    await page.getByRole("heading", { name: traceID, exact: true }).waitFor();
    await failedChild.waitFor({ state: "visible" });

    await page.getByRole("button", { name: "Back to list", exact: true }).click();
    const backURL = new URL(page.url());
    if (backURL.searchParams.has("trace_id") || backURL.searchParams.get("service") !== childService) {
      throw new Error(`Back did not preserve the service-filtered results: ${page.url()}`);
    }
    await rootResult.waitFor({ state: "visible" });
    await idResult.click();
    const idOpenedHeading = page.getByRole("heading", { name: traceID, exact: true });
    await idOpenedHeading.waitFor({ state: "visible" });
    await page.waitForFunction(
      (id) =>
        document.activeElement?.getAttribute("id") === "selected-trace-title" &&
        document.activeElement.textContent === id,
      traceID,
    );
    const idURL = new URL(page.url());
    if (
      idURL.searchParams.get("trace_id") !== traceID ||
      idURL.searchParams.get("service") !== childService
    ) {
      throw new Error(`ID action changed the filtered URL unexpectedly: ${page.url()}`);
    }
    await page.getByRole("button", { name: "Back to list", exact: true }).click();
    const finalURL = new URL(page.url());
    if (
      finalURL.searchParams.has("trace_id") ||
      finalURL.searchParams.get("service") !== childService
    ) {
      throw new Error(`ID Back did not preserve the filtered results: ${page.url()}`);
    }

    if (pageErrors.length) {
      throw new Error(`browser page errors: ${pageErrors.join("; ")}`);
    }
    console.log(`browser trace path ok: ${searchURL} -> ${sharedURL} -> Back`);
  } finally {
    await browser.close();
  }
}

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

await main();
