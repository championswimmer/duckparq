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

for (const removed of [
  "DUCKPARQ_INGEST_TOKEN",
  "DUCKPARQ_INGEST_API_KEYS",
  "DUCKPARQ_AGENT_TOKEN",
  "DUCKPARQ_AGENT_API_KEYS",
]) {
  assert(
    templateDuckparq.variables?.[removed] === undefined,
    `service.duckparq must not define ${removed}: env-based API keys are no longer supported`,
  );
}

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

assert(
  templateCollector.variables?.DUCKPARQ_INGEST_TOKEN !== undefined &&
    templateCollector.variables.DUCKPARQ_INGEST_TOKEN.type !== "reference",
  "service.otel-collector must take DUCKPARQ_INGEST_TOKEN as its own (pasted) named key, not a reference to duckparq",
);

// 2. Validate personal production Railway config (deploy/railway/production.ts)
const prod = await evaluate(productionProgram, "duckparq");
for (const addr of [
  ...templateExpected,
  "service.duckparq-site",
  "service.demo.duckparq.com",
]) {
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
    siteDomains["duckparq.com"]?.port === 8080,
  "Production service.duckparq-site must declare custom domain duckparq.com on port 8080",
);
assert(
  siteService?.build?.builder === "DOCKERFILE" &&
    siteService.build.dockerfilePath === "Dockerfile",
  "Production service.duckparq-site must build the site Dockerfile",
);
assert(
  siteService.deploy?.healthcheckPath === "/",
  "Production service.duckparq-site must configure healthcheckPath /",
);

const demoService = prod.servicesByAddress.get("service.demo.duckparq.com");
assert(demoService, "Missing service.demo.duckparq.com in production config");
assert(
  demoService.deploy?.numReplicas === 1,
  "service.demo.duckparq.com must run with numReplicas === 1",
);
assert(
  demoService.deploy?.healthcheckPath === "/api/v1/health",
  "service.demo.duckparq.com must configure healthcheckPath /api/v1/health",
);
assert(
  demoService.networking?.customDomains?.["demo.duckparq.com"]?.port === 8080,
  "service.demo.duckparq.com must declare custom domain demo.duckparq.com on port 8080",
);
assert(
  literalValue(demoService.variables?.DUCKPARQ_DEMO_MODE) === "true",
  "service.demo.duckparq.com must set DUCKPARQ_DEMO_MODE=true",
);
assert(
  literalValue(demoService.variables?.DUCKPARQ_ADMIN_PASSWORD) === "duckparq",
  "service.demo.duckparq.com must set DUCKPARQ_ADMIN_PASSWORD=duckparq",
);
assert(
  !demoService.volumeMounts ||
    Object.keys(demoService.volumeMounts).length === 0,
  "service.demo.duckparq.com must use ephemeral local disk, not a shared/persistent volumeMount",
);
for (const forbidden of [
  "DUCKPARQ_S3_ENDPOINT",
  "DUCKPARQ_S3_BUCKET",
  "DUCKPARQ_S3_REGION",
  "DUCKPARQ_S3_ACCESS_KEY_ID",
  "DUCKPARQ_S3_SECRET_ACCESS_KEY",
  "DUCKPARQ_S3_PREFIX",
]) {
  assert(
    demoService.variables?.[forbidden] === undefined,
    `service.demo.duckparq.com must not define ${forbidden} (must stay disconnected from prod S3)`,
  );
}
for (const [key, val] of Object.entries(demoService.variables ?? {})) {
  assert(
    val?.type !== "reference",
    `service.demo.duckparq.com variable ${key} must not reference prod resources`,
  );
}
const prodCollector = prod.servicesByAddress.get("service.otel-collector");
assert(
  literalValue(prodCollector?.variables?.DUCKPARQ_ENDPOINT) ===
    "http://${{duckparq.RAILWAY_PRIVATE_DOMAIN}}:8080",
  "Production otel-collector must only target prod duckparq, not demo.duckparq.com",
);

console.log(
  `Railway IaC validated (template: ${template.addresses.join(", ")}; production: ${prod.addresses.join(", ")})`,
);
