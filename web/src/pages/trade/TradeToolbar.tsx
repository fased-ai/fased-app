import type { ChartTiles } from "./useChartTiles";
import type { TerminalLayout } from "./useTerminalLayout";
import type { TradeControls } from "./useTradeControls";
import type { TradeSummary } from "./useTradeSummary";
import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import type { TradeInstruments } from "./useTradeInstruments";
import { updateDataPlugin } from "../../data-plugins";
import { pluginIdForMarketVenue, type TradeLinkGroup } from "../../market-data";
import { TradeHeaderBar } from "../../components/trade/TradeHeaderBar";
import {
  TradeWorkspaceCompactTabs,
  TradeWorkspaceMenu,
} from "../../components/trade/TradeWorkspaceMenu";
import {
  applyTemplateToActiveWorkspace,
  createTradeWorkspace,
  deleteTemplate,
  deleteTradeWorkspace,
  duplicateTradeWorkspace,
  importWorkspaceStoreJson,
  renameTradeWorkspace,
  resetAllWorkspaces,
  saveWorkspaceAsTemplate,
  selectTradeWorkspace,
  toggleCompactTabs,
} from "../../trade-workspaces";
export function TradeToolbar({
  chartTiles,
  terminalLayout,
  controls,
  tradeSummary,
  session,
  tradeLayout,
  tradeInstruments,
  handleToggleWatchlist,
  isActiveWatchlisted,
}: {
  chartTiles: ChartTiles;
  terminalLayout: TerminalLayout;
  controls: TradeControls;
  tradeSummary: TradeSummary;
  session: TradeSession;
  tradeLayout: TradeLayout;
  tradeInstruments: TradeInstruments;
  handleToggleWatchlist: () => Promise<void>;
  isActiveWatchlisted: boolean;
}) {
  return (
    <>
      {!tradeLayout.popoutPane && (
        <TradeHeaderBar
          t={session.t}
          activeTile={chartTiles.activeTile}
          activeInstrument={tradeInstruments.activeInstrument}
          activeSolanaMeta={tradeInstruments.activeSolanaMeta}
          enabledExchanges={tradeSummary.chartVenueChoices}
          hlNetwork={session.hlNetwork}
          lighterNetwork={session.lighterNetwork}
          hlInstruments={session.hlInstruments}
          customFeeds={session.customFeeds}
          solanaBalance={session.solanaBalance}
          activeSolanaAudit={session.activeSolanaAudit}
          solanaAuditBusy={session.solanaAuditBusy}
          onRefreshSolanaAudit={tradeInstruments.handleRefreshSolanaAudit}
          showReferenceFeeds={Boolean(tradeLayout.config.showReferenceFeeds)}
          onToggleReferenceFeeds={(show) =>
            tradeLayout.setConfig((prev) => ({
              ...prev,
              showReferenceFeeds: show,
            }))
          }
          isWatchlisted={isActiveWatchlisted}
          onToggleWatchlist={() => void handleToggleWatchlist()}
          feedsActive={tradeSummary.feedsActive}
          feedsBusy={session.feedsBusy}
          terminalTemplate={tradeLayout.config.terminalTemplate ?? "compact"}
          freeform={Boolean(tradeLayout.config.freeform)}
          customTemplates={tradeLayout.wsStore.templates}
          onSelectTerminalTemplate={terminalLayout.handleSelectTerminalTemplate}
          onResetLayout={() => {
            tradeLayout.setConfig((prev) => ({
              ...prev,
              freeformLayout: undefined,
            }));
            if (!tradeLayout.config.freeform) {
              session.update({ layoutPreset: "default" });
            }
            session.setFreeformResetNonce((n) => n + 1);
          }}
          onSaveCustomTemplate={(name) =>
            tradeLayout.setWsStore((prev) =>
              saveWorkspaceAsTemplate(prev, name),
            )
          }
          onApplyCustomTemplate={(tplId) => {
            const target = tradeLayout.wsStore.templates.find(
              (item) => item.id === tplId,
            );
            tradeLayout.setWsStore((prev) =>
              applyTemplateToActiveWorkspace(prev, tplId),
            );
            if (target?.config.freeform) {
              session.setFreeformResetNonce((n) => n + 1);
            }
          }}
          onDeleteCustomTemplate={(tplId) =>
            tradeLayout.setWsStore((prev) => deleteTemplate(prev, tplId))
          }
          onAddPane={terminalLayout.handleAddOrFocusPane}
          addPaneMenuNonce={session.addPaneMenuNonce}
          workspaceBarOpen={tradeLayout.wsStore.compactTabs}
          onToggleWorkspaceBar={() =>
            tradeLayout.setWsStore((prev) => toggleCompactTabs(prev))
          }
          workspaceMenu={
            <TradeWorkspaceMenu
              store={tradeLayout.wsStore}
              layout={tradeLayout.config.layout}
              layoutPreset={session.preferences.layoutPreset}
              freeform={Boolean(tradeLayout.config.freeform)}
              syncCrosshair={tradeLayout.config.syncCrosshair}
              syncSymbol={Boolean(tradeLayout.config.syncSymbol)}
              syncInterval={Boolean(tradeLayout.config.syncInterval)}
              linkGroup={
                (tradeLayout.config.linkGroup as TradeLinkGroup) ?? "none"
              }
              onSetLayout={chartTiles.setLayout}
              onSetLayoutPreset={(nextPreset) => {
                session.update({ layoutPreset: nextPreset });
                tradeLayout.setConfig((prev) =>
                  prev.freeform ? { ...prev, freeform: false } : prev,
                );
              }}
              onToggleCrosshair={() =>
                tradeLayout.setConfig((prev) => ({
                  ...prev,
                  syncCrosshair: !prev.syncCrosshair,
                }))
              }
              onToggleSyncSymbol={() =>
                tradeLayout.setConfig((prev) => ({
                  ...prev,
                  syncSymbol: !prev.syncSymbol,
                }))
              }
              onToggleSyncInterval={() =>
                tradeLayout.setConfig((prev) => ({
                  ...prev,
                  syncInterval: !prev.syncInterval,
                }))
              }
              onSetLinkGroup={(group) =>
                tradeLayout.setConfig((prev) => ({
                  ...prev,
                  linkGroup: group,
                }))
              }
              onResetAllWorkspaces={() => {
                tradeLayout.setWsStore((prev) => resetAllWorkspaces(prev));
                session.setFreeformResetNonce((n) => n + 1);
              }}
              onImportBackup={(raw) => {
                const res = importWorkspaceStoreJson(raw, tradeLayout.wsStore);
                if (!res.ok) return { ok: false, error: res.error };
                tradeLayout.setWsStore(res.store);
                return { ok: true };
              }}
            />
          }
          killSwitchActive={session.trade?.killSwitchActive}
          tradeBusy={session.tradeBusy}
          coreReady={session.core.mode === "ready"}
          onSelectMarket={async (sel) => {
            if (!chartTiles.activeTile) return;
            const vLow = sel.venue.trim().toLowerCase();
            const pluginId = pluginIdForMarketVenue(vLow);
            if (
              session.core.mode === "ready" &&
              vLow &&
              vLow !== "custom" &&
              (!session.enabledExchanges ||
                (!session.enabledExchanges.includes(vLow) &&
                  !session.enabledExchanges.includes(pluginId)))
            ) {
              await updateDataPlugin(session.core, pluginId, {
                enabled: true,
                dataFeedEnabled: true,
              }).catch(() => {});
              session.setEnabledExchanges((prev) => {
                const base = prev ? [...prev] : [];
                if (!base.includes(vLow)) base.push(vLow);
                if (!base.includes(pluginId)) base.push(pluginId);
                return base;
              });
            }
            chartTiles.updateTile({
              ...chartTiles.activeTile,
              venue: sel.venue,
              symbol: sel.symbol,
              coinId: sel.coinId,
              label: sel.label,
              pool: undefined,
              ...(sel.venue !== "solana" ? { priceMode: undefined } : {}),
            });
          }}
          onToggleFeeds={(enable) =>
            void tradeSummary.handleToggleFeeds(enable)
          }
          onToggleKill={(active) => void controls.handleToggleKill(active)}
        />
      )}

      {!tradeLayout.popoutPane && (
        <TradeWorkspaceCompactTabs
          store={tradeLayout.wsStore}
          onSelect={(id) =>
            tradeLayout.setWsStore((prev) => selectTradeWorkspace(prev, id))
          }
          onCreate={() =>
            tradeLayout.setWsStore((prev) =>
              toggleCompactTabs(createTradeWorkspace(prev), true),
            )
          }
          onDuplicate={(id) =>
            tradeLayout.setWsStore((prev) =>
              toggleCompactTabs(duplicateTradeWorkspace(prev, id), true),
            )
          }
          onRename={(id, name) =>
            tradeLayout.setWsStore((prev) =>
              renameTradeWorkspace(prev, id, name),
            )
          }
          onDelete={(id) =>
            tradeLayout.setWsStore((prev) => deleteTradeWorkspace(prev, id))
          }
          onHideBar={() =>
            tradeLayout.setWsStore((prev) => toggleCompactTabs(prev, false))
          }
        />
      )}
    </>
  );
}
