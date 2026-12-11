import { defineRailway } from "railway/iac";
import { buildDuckparqProject } from "./template.ts";

// Turnkey, generic Railway template for duckparq.
// Provisions duckparq-storage, duckparq-data, duckparq, and otel-collector
// with secure-by-default ingest auth (named DB keys; the collector's token is pasted in after first deploy).
// Personal production overrides live in ./production.ts.
export default defineRailway((ctx) => buildDuckparqProject(ctx));
