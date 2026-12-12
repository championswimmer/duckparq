import { afterEach } from "vitest";
import { cleanup } from "@testing-library/react";
import { invalidateServiceLookups } from "../lib/tags";

afterEach(() => {
  cleanup();
  invalidateServiceLookups();
});
