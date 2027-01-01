import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { it, expect, vi } from "vitest";
import { TradeHeaderBar } from "./components/trade/TradeHeaderBar";
import { ShellWalletSummary } from "./components/ShellWalletSummary";
import { orderAccountLabel } from "./trading-context";
vi.mock("./workspace", () => ({
  useWorkspace: () => ({
    core: { mode: "ready" },
    tradeSelection: { selectedAccountId: "paper" },
  }),
}));
vi.mock("./ui-preferences", () => ({ useUI: () => ({ t: (k: string) => k }) }));
it("keeps order identity separate from asset totals and chart network", () => {
  const html = renderToStaticMarkup(createElement(ShellWalletSummary));
  expect(html).toContain("Order account · Paper");
  expect(html).toContain("Paper equity");
});
it("names the market feed and distinguishes pausing quotes from an emergency stop", () => {
  const html = renderToStaticMarkup(
    createElement(TradeHeaderBar, {
      t: (key: string) => key,
      activeTile: { venue: "lighter", symbol: "BTC" } as NonNullable<
        Parameters<typeof TradeHeaderBar>[0]["activeTile"]
      >,
      lighterNetwork: "testnet",
      feedsActive: true,
      feedsBusy: false,
      killSwitchActive: false,
      tradeBusy: false,
      coreReady: true,
      onToggleFeeds: vi.fn(),
      onToggleKill: vi.fn(),
    }),
  );
  expect(html).toContain("Market · Testnet");
  expect(html).toContain("Pause quotes");
  expect(html).toContain(">Emergency stop<");
});
it("does not infer live, test or Paper from a missing or ambiguous account", () => {
  const v = [
    { id: "a", network: "mainnet" },
    { id: "b", network: "testnet" },
  ];
  const sol = [{ id: "s", rpc: { cluster: "devnet" } }];
  expect(orderAccountLabel("paper", v, sol)).toBe("Paper");
  expect(orderAccountLabel("venue:a", v, sol)).toBe("Live");
  expect(orderAccountLabel("venue:b", v, sol)).toBe("Testnet");
  expect(orderAccountLabel("@wallet:s", v, sol)).toBe("Devnet");
  for (const id of ["venue:", "venue:d", "@wallet:a", "invalid", "@wallet:w"])
    expect(
      orderAccountLabel(id, v, [
        { id: "w", role: "watch", rpc: { cluster: "mainnet-beta" } },
      ]),
    ).toBe("Unavailable");
  expect(
    orderAccountLabel("venue:a", [...v, { id: "a", network: "testnet" }], []),
  ).toBe("Unavailable");
  expect(orderAccountLabel("venue:a", [{ id: "a" }], [])).toBe("Unavailable");
});
