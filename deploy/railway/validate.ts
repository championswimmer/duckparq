import { createRailwayContext } from "railway/iac";
import program from "./railway.ts";

const ctx = createRailwayContext({
  environment: "production",
  projectName: "duckparq",
});

const def = await program(ctx, (name, definition) => ({ name, ...definition }));
const resources = (def.resources ?? []).flat();
const addresses: string[] = resources.map((r) => r.address);

const expected = [
  "bucket.duckparq-storage",
  "volume.duckparq-data",
  "service.duckparq",
  "service.otel-collector",
  "service.duckparq-site",
];

for (const addr of expected) {
  if (!addresses.includes(addr)) {
    throw new Error(`Missing expected Railway resource: ${addr}`);
  }
}

const servicesByAddress = new Map(
  resources
    .filter((r) => r.type === "service")
    .map((r) => [r.address, r]),
);

const duckparqService = servicesByAddress.get("service.duckparq");
if (
  duckparqService?.networking?.customDomains?.["app.duckparq.com"]?.port !== 8080
) {
  throw new Error(
    "service.duckparq must declare custom domain app.duckparq.com on port 8080",
  );
}

const siteService = servicesByAddress.get("service.duckparq-site");
const siteDomains = siteService?.networking?.customDomains;
if (
  !siteDomains ||
  !("duckparq.com" in siteDomains) ||
  siteDomains["duckparq.com"]?.port != null
) {
  throw new Error(
    "service.duckparq-site must declare custom domain duckparq.com without a target port",
  );
}

console.log(
  `Railway IaC validated (${def.name}): ${addresses.join(", ")}`
);
