import { expect, it } from "vitest";
import { oracleCoverage } from "./mine-oracle-history";

const full = Array.from({ length: 6 }, (_, i) => ({
  phase: Math.floor(i / 3),
  recorder: i % 3,
  status: "valid",
  medianP2: "9200123",
}));
function check(reports: unknown, round = "2677") {
  return oracleCoverage({ round, reports }, "2677");
}
it("counts both windows independently and never converts missing evidence to a vote", () => {
  expect(check(full)).toMatchObject({ status: "Verified", open: 3, close: 3 });
  const missing = full.map(({ phase, recorder }) => ({
    phase,
    recorder,
    status: "missing",
  }));
  expect(check(missing).status).toBe("Missing");
  expect(check([...full.slice(0, 3), ...missing.slice(3)])).toMatchObject({
    status: "Incomplete",
    open: 3,
    close: 0,
  });
  expect(
    check(missing.map((r) => ({ ...r, status: "unavailable" }))).status,
  ).toBe("Unavailable");
  expect(
    check([...full.slice(0, 5), { ...missing[5], status: "invalid" }]).status,
  ).toBe("Invalid evidence");
});
it("rejects mismatched rounds, duplicate windows and impossible proof fields", () => {
  expect(() => check(full, "2676")).toThrow();
  expect(() => check(full.slice(0, 5))).toThrow();
  for (const first of [
    full[1],
    { ...full[0], status: "missing" },
    { ...full[0], status: "new" },
    ...["0", "0.1", "2000000000000001", 123, undefined].map((medianP2) => ({
      ...full[0],
      medianP2,
    })),
  ]) {
    expect(() => check([first, ...full.slice(1)])).toThrow();
  }
});
