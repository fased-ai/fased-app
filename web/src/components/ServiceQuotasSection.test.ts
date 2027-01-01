import { expect, it } from "vitest";
import { providerHoldNote, quotaUSD } from "./ServiceQuotasSection";
import { dictionaries } from "../ui-language-catalog";

it("shows unresolved provider bounds without adding them to spend", () => {
  const hold = {
    heldRequestsMonth: 2,
    heldTodayMicroUsd: 90,
    heldMonthMicroUsd: 102048,
  };
  const en = (s: string) => s;
  expect(providerHoldNote({}, en)).toBe("");
  expect(providerHoldNote({ ...hold, heldRequestsMonth: 0 }, en)).toBe("");
  const note = providerHoldNote(hold, en);
  expect(note).toContain("$0.00009");
  expect(note).toContain("$0.102048");
  expect(note).toContain("2");
  expect(note).toContain("before retrying");
  expect(note).not.toContain("$0.102138");
  expect(quotaUSD(0.010015)).toBe("$0.010015");
  expect(quotaUSD(0.01)).toBe("$0.01");
  expect(quotaUSD(0)).toBe("$0.00");
  expect(providerHoldNote({ heldRequestsMonth: 1 }, en)).not.toContain("$0.00");
  for (const dict of Object.values(dictionaries)) {
    for (const q of [hold, { heldRequestsMonth: 1 }]) {
      const text = providerHoldNote(q, (key) => dict[key]);
      expect(text).toContain(String(q.heldRequestsMonth));
      expect(text).not.toMatch(/\{\w+\}|undefined|provider billing/);
    }
  }
});

it("explains the block for mixed and legacy holds only when a USD cap applies", () => {
  const en = (key: string) => key;
  const q = { heldRequestsMonth: 2, heldMonthMicroUsd: 10000, maxDailyUsd: 1 };
  for (const rule of [
    q,
    { ...q, pricedHoldsMonth: 1 },
    { ...q, maxDailyUsd: 0, maxMonthlyUsd: 1 },
  ]) {
    expect(providerHoldNote(rule, en)).toContain("USD cap");
    for (const dict of Object.values(dictionaries))
      expect(providerHoldNote(rule, (key) => dict[key])).not.toMatch(
        /undefined|USD cap/,
      );
  }
  expect(providerHoldNote({ ...q, pricedHoldsMonth: 2 }, en)).not.toContain(
    "USD cap",
  );
  expect(providerHoldNote({ ...q, maxDailyUsd: 0 }, en)).not.toContain(
    "USD cap",
  );
});
