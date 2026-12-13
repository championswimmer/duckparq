import { defineRailway, github, service } from "railway/iac";
import { buildDuckparqProject } from "./template.ts";

// Personal production Railway IaC configuration with custom domains and marketing site.
export default defineRailway((ctx) =>
  buildDuckparqProject(ctx, {
    volumeRegion: "us-east4-eqdc4a",
    customDomain: "app.duckparq.com",
    extraResources: [
      service("duckparq-site", {
        source: github("championswimmer/duckparq", {
          branch: "main",
          rootDirectory: "site",
        }),
        build: {
          builder: "RAILPACK",
        },
        networking: {
          customDomains: {
            "duckparq.com": {},
          },
        },
        cdn: {
          enabled: true,
        },
      }),
    ],
  }),
);
