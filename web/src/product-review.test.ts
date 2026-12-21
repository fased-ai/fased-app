import { expect, test } from "vitest";
import {
  NEWS_DESK_TEMPLATES,
  NEWS_PANE_CATALOG,
  NEWS_TOPIC_OPTIONS,
} from "./components/news/news-desk-templates";
import { OVERVIEW_PANE_CATALOG } from "./components/overview/overview-templates";
import {
  TRADE_PANE_CATALOG,
  TRADE_TERMINAL_TEMPLATES,
} from "./components/trade/trade-terminal-templates";
test("public catalogs and layouts exclude undecided capabilities", () => {
  for (const catalog of [
    NEWS_DESK_TEMPLATES,
    NEWS_PANE_CATALOG,
    NEWS_TOPIC_OPTIONS,
    OVERVIEW_PANE_CATALOG,
    TRADE_PANE_CATALOG,
    TRADE_TERMINAL_TEMPLATES,
  ]) {
    expect(
      JSON.stringify(catalog).match(
        /"(livetv|live_tv|equities-ai|equities|options)"/g,
      ),
    ).toBeNull();
  }
});

import { getApiProviderGuide } from "./components/shared/api-provider-guides";
import { STRATEGY_WORKFLOW_TEMPLATES } from "./components/trade/strategy-workflow-templates";
import { addOverviewPane } from "./components/overview/overview-templates";
test("news onboarding and strategy catalog stay in scope", () => {
  expect(NEWS_DESK_TEMPLATES.flatMap((t) => t.autoPacks ?? [])).not.toContain(
    "sec-filings",
  );
  expect(STRATEGY_WORKFLOW_TEMPLATES.map((t) => t.id)).not.toContain(
    "wf-news-sec-8k-pead-drift",
  );
});
test("no setup guides for excluded news feeds", () => {
  for (const id of ["x_list", "alpaca", "alpaca-news-ws"])
    expect(getApiProviderGuide(id)).toBeUndefined();
});
test("stale overview requests cannot reinsert TV", () =>
  expect(addOverviewPane([], "live_tv" as never)).toEqual([]));

test("retired implementations are absent from the source tree", () => {
  const dormant = import.meta.glob(
    [
      "../../internal/{cloud,swarm,cex,equities,venues}/*.go",
      "../../internal/core/{wallet_osint,solana_defi,wallet_bridge_privacy}.go",
      "../../internal/wallets/{evacuate,near_intents,evm_routes,solana_routes}.go",
      "../../internal/onchain/solana_defi*.go",
      "../../internal/marketdata/options_gex.go",
      "../../internal/worldintel/{x_list,x_catalog,live_video}.go",
      "./components/wallets/{EvmBridgeModal,EvmReceiveModal,WalletOsintPanel,OsintBubbleGraph,EvacuateVaultModal,ExportPrivateKeyModal}.tsx",
      "./components/news/{NewsLiveTvPanel.tsx,NewsLiveStreamsModal.tsx,live-streams-catalog.ts}",
    ],
    { query: "?raw" },
  );
  expect(Object.keys(dormant)).toEqual([]);
});

import {
  TRADING_DEFAULT_OPERATIONS,
  TRADING_DEFAULT_PROGRAMS,
  CORE_SOLANA_PROGRAMS,
  JUPITER_V6_PROGRAM_ID,
} from "./components/wallets/wallet-helpers";
test("new trading policies grant only supported Solana programs and operations", () => {
  expect(
    TRADING_DEFAULT_OPERATIONS.filter((op) => op.startsWith("solana.defi.")),
  ).toEqual([]);
  expect(TRADING_DEFAULT_OPERATIONS).toContain("jupiter.swap");
  expect(TRADING_DEFAULT_PROGRAMS).toEqual([
    ...CORE_SOLANA_PROGRAMS,
    JUPITER_V6_PROGRAM_ID,
  ]);
});
