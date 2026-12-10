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

console.log(
  `Railway IaC validated (${def.name}): ${addresses.join(", ")}`
);
