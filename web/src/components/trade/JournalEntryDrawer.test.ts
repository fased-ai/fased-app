import { expect, it, vi } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { JournalEntry } from "../../quantlab-desk";
import { JournalEntryDrawer } from "./JournalEntryDrawer";
vi.mock("../../core", () => ({ useCore: () => ({ mode: "offline" }) }));
vi.mock("../../ui-preferences", () => ({
  useUI: () => ({ t: (key: string) => key }),
}));
vi.mock("../shared/MarketAssetIcon", () => ({ MarketAssetIcon: () => null }));
it("keeps execution values read-only and user notes editable", () => {
  const render = (seat: string, cycleId: string) =>
    renderToStaticMarkup(
      createElement(JournalEntryDrawer, {
        detailEntry: {
          id: "abc",
          cycleId,
          seat,
          venue: "lighter",
          symbol: "BTC",
          mode: "testnet",
          side: "long",
          quantity: 1,
          feeUsd: 0.00000123,
        } as JournalEntry,
        busy: false,
        setBusy: vi.fn(),
        setError: vi.fn(),
        setNotice: vi.fn(),
        setEntries: vi.fn(),
        close: vi.fn(),
        openShareCard: vi.fn(),
      }),
    );
  const receipt = render("lighter", "lighter_sync");
  expect(receipt).not.toContain("journal-delete-btn");
  expect(receipt).toContain('value="0.00000123"');
  expect(
    receipt
      .match(/<input[^>]*type="number"[^>]*>/g)
      ?.every((input) => input.includes("readOnly")),
  ).toBe(true);
  expect(receipt).toContain("<textarea");
  expect(render("USER", "abc")).toContain("journal-delete-btn");
});
