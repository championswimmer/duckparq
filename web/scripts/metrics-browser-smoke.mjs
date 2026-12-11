import { chromium } from "playwright-core";

const baseURL = process.env.DUCKPARQ_URL;
const password = process.env.DUCKPARQ_ADMIN_PASSWORD;
const metricName = process.env.METRIC_NAME;
const serviceName = process.env.METRIC_SERVICE;
const executablePath = process.env.CHROMIUM_EXECUTABLE || "/snap/bin/chromium";

for (const [name, value] of Object.entries({
  DUCKPARQ_URL: baseURL,
  DUCKPARQ_ADMIN_PASSWORD: password,
  METRIC_NAME: metricName,
  METRIC_SERVICE: serviceName,
})) {
  if (!value) throw new Error(`${name} is required for the browser smoke`);
}

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

const browser = await chromium.launch({
  executablePath,
  headless: true,
  args: ["--no-sandbox", "--disable-dev-shm-usage"],
});

try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  page.setDefaultTimeout(30_000);
  await page.goto(baseURL, { waitUntil: "domcontentloaded" });

  await page.getByLabel("Admin Password").fill(password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByRole("button", { name: "Metrics", exact: true }).click();
  await page.getByRole("heading", { name: "Metrics Explorer" }).waitFor();

  await page.getByLabel("Metric name or prefix").fill(metricName);
  await page.getByRole("button", { name: "Find metrics" }).click();
  await page.getByLabel("Service").selectOption(serviceName);

  const metricButton = page.getByRole("button", {
    name: new RegExp(escapeRegExp(metricName)),
  });
  await metricButton.waitFor();
  await metricButton.click();
  await page.getByLabel("Group series by").selectOption("http.route");

  await page.getByRole("heading", { name: "Histogram p95" }).waitFor();
  await page.waitForFunction(({ metricName, serviceName }) => {
    const url = new URL(window.location.href);
    return url.searchParams.get("metric") === metricName &&
      url.searchParams.get("service") === serviceName &&
      url.searchParams.get("group_by") === "http.route";
  }, { metricName, serviceName });

  async function openPointTableWithKeyboard() {
    const summary = page.getByText("Accessible point values", { exact: true });
    await summary.waitFor();
    await summary.focus();
    await page.keyboard.press("Enter");
    const table = page.getByRole("table", { name: "Metric point values by UTC timestamp, gaps are marked missing" });
    await table.waitFor({ state: "visible" });
    await table.getByRole("columnheader", { name: "/fast (ms)" }).waitFor();
    await table.getByRole("columnheader", { name: "/slow (ms)" }).waitFor();
    return table;
  }

  await openPointTableWithKeyboard();
  await page.reload({ waitUntil: "domcontentloaded" });
  await page.getByRole("heading", { name: "Histogram p95" }).waitFor();
  if (await page.getByLabel("Group series by").inputValue() !== "http.route") {
    throw new Error("metric grouping did not survive page URL reload");
  }
  await openPointTableWithKeyboard();

  console.log(
    `  browser smoke ok: login, search, select, route grouping, keyboard table, URL reload (${metricName})`,
  );
} finally {
  await browser.close();
}
