import {
  createRailwayContext,
  type ProjectDefinition,
  type RailwayProgram,
  type ServiceNode,
  type VariableValue,
} from "railway/iac";
import templateProgram from "./railway.ts";
import productionProgram from "./production.ts";

function literalValue(v: VariableValue | undefined): string | null | undefined {
  if (!v) return undefined;
  if (v.type === "literal") return v.value;
  if (v.type === "raw") return v.value.value;
  return undefined;
}

function assert(condition: unknown, message: string): asserts condition {
  if (!condition) {
    throw new Error(message);
  }
}

async function evaluate(
  program: RailwayProgram,
  projectName: string,
): Promise<{
  def: ProjectDefinition;
  addresses: string[];
  servicesByAddress: Map<string, ServiceNode>;
}> {
  const ctx = createRailwayContext({
    environment: "production",
    projectName,
  });
  const def = await program(ctx, (name, definition) => ({
    name,
    ...definition,
  }));
  const resources = (def.resources ?? []).flat();
  const addresses = resources.map((r) => r.address);
  const servicesByAddress = new Map(
    resources
      .filter((r): r is ServiceNode => r.type === "service")
      .map((r) => [r.address, r]),
  );
  return { def, addresses, servicesByAddress };
}

// 1. Validate generic turnkey Railway template (deploy/railway/railway.ts)
const template = await evaluate(templateProgram, "duckparq");
const templateExpected = [
  "bucket.duckparq-storage",
  "volume.duckparq-data",
  "service.duckparq",
  "service.otel-collector",
];

assert(
  template.addresses.length === templateExpected.length,
  `Generic template must provision exactly ${templateExpected.length} resources, got: ${template.addresses.join(", ")}`,
);
for (const addr of templateExpected) {
  assert(
    template.addresses.includes(addr),
    `Missing expected Railway resource in generic template: ${addr}`,
  );
}

const templateDuckparq = template.servicesByAddress.get("service.duckparq");
assert(templateDuckparq, "Missing service.duckparq in generic template");
assert(
  !templateDuckparq.networking?.customDomains ||
    Object.keys(templateDuckparq.networking.customDomains).length === 0,
  "Generic template service.duckparq must not hardcode personal customDomains",
);
assert(
  templateDuckparq.deploy?.numReplicas === 1,
  "service.duckparq must run with numReplicas === 1 for single-writer DuckDB",
);
assert(
  templateDuckparq.deploy?.healthcheckPath === "/api/v1/health",
  "service.duckparq must configure healthcheckPath /api/v1/health",
);
assert(
  literalValue(templateDuckparq.variables?.DUCKPARQ_HOT_RETENTION) === "24h",
  "service.duckparq must set DUCKPARQ_HOT_RETENTION=24h",
);
assert(
  literalValue(templateDuckparq.variables?.DUCKPARQ_INGEST_AUTH_REQUIRED) ===
    "true",
  "service.duckparq must set DUCKPARQ_INGEST_AUTH_REQUIRED=true",
);

const duckparqIngestToken = templateDuckparq.variables?.DUCKPARQ_INGEST_TOKEN;
assert(
  duckparqIngestToken?.type === "raw" &&
    Boolean(duckparqIngestToken.value.generator),
  "service.duckparq must auto-provision DUCKPARQ_INGEST_TOKEN with a generator",
);

const templateCollector = template.servicesByAddress.get(
  "service.otel-collector",
);
assert(
  templateCollector,
  "Missing service.otel-collector in generic template",
);
assert(
  templateCollector.deploy?.healthcheckPath === "/",
  "service.otel-collector must configure healthcheckPath /",
);
assert(
  literalValue(templateCollector.variables?.PORT) === "13133",
  "service.otel-collector must set PORT=13133 for health_check probe",
);
assert(
  literalValue(templateCollector.variables?.DUCKPARQ_ENDPOINT) ===
    "http://${{duckparq.RAILWAY_PRIVATE_DOMAIN}}:8080",
  "service.otel-collector must target duckparq private domain on port 8080",
);

const collectorIngestToken =
  templateCollector.variables?.DUCKPARQ_INGEST_TOKEN;
assert(
  collectorIngestToken?.type === "reference" &&
    collectorIngestToken.resource === "service.duckparq" &&
    collectorIngestToken.output === "DUCKPARQ_INGEST_TOKEN",
  "service.otel-collector must reference service.duckparq DUCKPARQ_INGEST_TOKEN",
);

// 2. Validate personal production Railway config (deploy/railway/production.ts)
const prod = await evaluate(productionProgram, "duckparq");
for (const addr of [...templateExpected, "service.duckparq-site"]) {
  assert(
    prod.addresses.includes(addr),
    `Missing expected Railway resource in production config: ${addr}`,
  );
}

const prodDuckparq = prod.servicesByAddress.get("service.duckparq");
assert(
  prodDuckparq?.networking?.customDomains?.["app.duckparq.com"]?.port === 8080,
  "Production service.duckparq must declare custom domain app.duckparq.com on port 8080",
);

const siteService = prod.servicesByAddress.get("service.duckparq-site");
const siteDomains = siteService?.networking?.customDomains;
assert(
  siteDomains &&
    "duckparq.com" in siteDomains &&
    siteDomains["duckparq.com"]?.port == null,
  "Production service.duckparq-site must declare custom domain duckparq.com without a target port",
);

console.log(
  `Railway IaC validated (template: ${template.addresses.join(", ")}; production: ${prod.addresses.join(", ")})`,
);
