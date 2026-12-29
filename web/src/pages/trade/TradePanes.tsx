import { symbolOverlayKey, type OrderflowTab } from "../../market-data";
import { TradeTerminalGrid } from "../../components/trade/TradeTerminalGrid";
import { applyTemplateToActiveWorkspace } from "../../trade-workspaces";
import type { TradeModel } from "./useTradeWorkspace";
import type { ComponentProps } from "react";
function accountPaneProps(model: TradeModel) {
  const { session, tradeSummary } = model;
  return {
    paperAccount:
      session.selectedAccountId === "paper" ? tradeSummary.paperAccount : null,
    openPaperPositions:
      session.selectedAccountId === "paper"
        ? tradeSummary.openPaperPositions
        : [],
    trade: session.trade
      ? {
          ...session.trade,
          hlRiskSync: model.hlRiskSync,
          plans: session.selectedVenueAccount
            ? session.trade.plans.filter((p) => !p.simulated)
            : session.selectedAccountId === "paper"
              ? session.trade.plans.filter((p) => p.simulated)
              : [],
          paperFills:
            session.selectedAccountId === "paper"
              ? session.trade.paperFills
              : [],
          paperSpotBalances:
            session.selectedAccountId === "paper"
              ? session.trade.paperSpotBalances
              : [],
          paperFunding:
            session.selectedAccountId === "paper"
              ? session.trade.paperFunding
              : [],
        }
      : null,
    accounts: session.accounts,
    solanaTriggers: session.selectedAccountId.startsWith("@wallet:")
      ? session.solanaTriggers
      : [],
    tradingTasks: session.tradingTasks,
    tasksPulseNonce: session.tasksPulseNonce,
    pendingApprovalCount: session.pendingApprovalCount,
    solanaBalance: session.selectedAccountId.startsWith("@wallet:")
      ? session.solanaBalance
      : null,
    solanaPnL: session.selectedAccountId.startsWith("@wallet:")
      ? session.solanaPnL
      : null,
    solanaFills: session.selectedAccountId.startsWith("@wallet:")
      ? session.solanaFills
      : [],
    allSolanaWallets: session.solanaWallets,
    quickSellPreset: session.quickSellPreset,
    selectedAccountId: session.selectedAccountId,
    selectedVenueAccount: session.selectedVenueAccount,
    subAccounts:
      session.selectedVenueAccount?.accountType === "hyperliquid_api"
        ? session.hlSubAccounts
        : [],
    selectedVaultAddress:
      session.selectedVenueAccount?.accountType === "hyperliquid_api"
        ? session.activeHlVault
        : "",
    onChangeVaultAddress:
      session.selectedVenueAccount?.accountType === "hyperliquid_api"
        ? session.setActiveHlVault
        : undefined,
    venueAccounts: session.venueAccounts,
    venuePositions: session.selectedVenueAccount ? session.venuePositions : [],
    venueOrders: session.selectedVenueAccount ? session.venueOrders : [],
    venueOrderHistory: session.selectedVenueAccount
      ? session.venueOrderHistory
      : [],
    spotBalances: session.hlSpotBalances,
    intelEvents: session.intelEvents,
    showEvents: session.showEvents,
    onToggleEvents: () => session.setShowEvents((v) => !v),
    initialSolanaMint: session.initialSolanaMint,
    prefillPrice: session.prefillPrice,
    prefillSide: session.prefillSide,
    prefillBracket: session.prefillBracket,
    accountEquityUsd:
      session.selectedVenueAccount?.accountValueUsd ||
      tradeSummary.paperAccount?.equityUsd ||
      10000,
    tradeBusy: session.tradeBusy,
    submittingOrder: session.submittingOrder,
    optimisticOrders: session.optimisticOrders,
    pendingCancelIds: session.pendingCancelIds,
  } satisfies Partial<ComponentProps<typeof TradeTerminalGrid>>;
}
export function TradePanes({ model }: { model: TradeModel }) {
  const {
    tradeLayout,
    session,
    catalogs,
    tradeAccountData,
    chartTiles,
    tradeInstruments,
    tradeDrawings,
    venueActions,
    chartOrders,
    terminalLayout,
    orderActions,
    swapActions,
    controls,
    tradeSummary,
    handleOpenNewsEvent,
    handleCreateTaskFromEvent,
  } = model;
  return (
    <TradeTerminalGrid
      t={session.t}
      config={tradeLayout.config}
      layoutPreset={session.preferences.layoutPreset}
      workspaceId={tradeLayout.activeWorkspace.id}
      freeform={Boolean(tradeLayout.config.freeform)}
      terminalTemplate={tradeLayout.config.terminalTemplate ?? "compact"}
      freeformResetNonce={session.freeformResetNonce}
      freeformFocusPane={session.freeformFocusPane}
      onSaveFreeformLayout={(nextLayout) =>
        tradeLayout.setConfig((prev) => ({
          ...prev,
          freeformLayout: nextLayout,
        }))
      }
      onAddFreeformChartTile={terminalLayout.addFreeformChartTile}
      onRemoveFreeformChartTile={terminalLayout.removeFreeformChartTile}
      onOpenAddPane={() => session.setAddPaneMenuNonce((n) => n + 1)}
      onResetFreeform={() => {
        tradeLayout.setConfig((prev) => ({
          ...prev,
          freeform: true,
          freeformLayout: undefined,
        }));
        session.setFreeformResetNonce((n) => n + 1);
      }}
      onSelectTerminalTemplate={terminalLayout.handleSelectTerminalTemplate}
      onReplayJournalEntry={(entry) => {
        const v =
          entry.venue && entry.venue !== "paper"
            ? entry.venue
            : chartTiles.activeTile?.venue || "hyperliquid";
        if (chartTiles.activeTile) {
          chartTiles.updateTile({
            ...chartTiles.activeTile,
            venue: v,
            symbol: entry.symbol,
            coinId: undefined,
            label: entry.symbol,
            pool: undefined,
          });
        }
        session.setJournalReplayOverlay({
          id: entry.id,
          venue: v,
          symbol: entry.symbol,
          side: entry.side,
          entryPrice: entry.entryPrice,
          exitPrice: entry.exitPrice,
          stopPrice: entry.stopPrice,
          targetPrice: entry.targetPrice,
          pnlUsd: entry.pnlUsd,
          pnlR: entry.pnlR ?? 0,
          createdAt: entry.createdAt,
          closedAt: entry.closedAt,
        });
      }}
      popoutPane={tradeLayout.popoutPane}
      popoutTileId={tradeLayout.popoutTileId}
      activeTile={chartTiles.activeTile}
      visibleTiles={chartTiles.visibleTiles}
      enabledExchanges={tradeSummary.chartVenueChoices}
      hlNetwork={
        chartTiles.activeTile?.venue.trim().toLowerCase() === "lighter"
          ? session.lighterNetwork
          : session.hlNetwork
      }
      hlInstruments={session.hlInstruments}
      activeInstrument={tradeInstruments.activeInstrument}
      activeSolanaMeta={tradeInstruments.activeSolanaMeta}
      activeSolanaAudit={session.activeSolanaAudit}
      solanaAuditBusy={session.solanaAuditBusy}
      onRefreshSolanaAudit={tradeInstruments.handleRefreshSolanaAudit}
      customFeeds={session.customFeeds}
      activeByokProviders={session.activeByokProviders}
      activeSolanaWalletId={tradeInstruments.activeSolanaWalletId}
      swapMarkerRefreshNonce={session.swapMarkerRefreshNonce}
      refreshNonce={session.refreshNonce}
      qtyInputRef={session.qtyInputRef}
      isZeroState={tradeSummary.isZeroState}
      feedsChecking={tradeSummary.feedsChecking}
      feedsBusy={session.feedsBusy}
      streamClient={session.streamClient}
      crosshairBus={session.crosshairBusRef.current ?? undefined}
      labScripts={session.labScripts}
      {...accountPaneProps(model)}
      onSelectActiveTile={(tileId) =>
        tradeLayout.setConfig((prev) =>
          prev.activeTileId === tileId
            ? prev
            : { ...prev, activeTileId: tileId },
        )
      }
      onUpdateTile={chartTiles.updateTile}
      onAddDrawing={tradeDrawings.addDrawing}
      onUpdateDrawing={tradeDrawings.updateDrawingPrice}
      onUpdateDrawingFull={tradeDrawings.updateDrawingFull}
      onDeleteDrawing={tradeDrawings.deleteSingleDrawing}
      onUndoDrawing={tradeDrawings.undoDrawings}
      onRedoDrawing={tradeDrawings.redoDrawings}
      drawingHistoryTick={session.drawingHistoryTick}
      canUndoDrawing={(tile) =>
        (session.drawingHistoryRef.current[
          symbolOverlayKey(tile.venue, tile.symbol)
        ]?.past.length ?? 0) > 0
      }
      canRedoDrawing={(tile) =>
        (session.drawingHistoryRef.current[
          symbolOverlayKey(tile.venue, tile.symbol)
        ]?.future.length ?? 0) > 0
      }
      onApplyModifyLine={chartOrders.handleApplyModifyLine}
      onAddPaperOrder={chartOrders.addPaperOrder}
      onClearOverlays={tradeDrawings.clearOverlays}
      onLoadWatchlistItem={(item) => void chartTiles.loadWatchlistItem(item)}
      onOpenNewsEvent={handleOpenNewsEvent}
      onCreateTaskFromEvent={handleCreateTaskFromEvent}
      onToggleFeeds={(enable) => void tradeSummary.handleToggleFeeds(enable)}
      onChangeOrderflowTab={(nextTab: OrderflowTab) =>
        tradeLayout.setConfig((prev) => ({
          ...prev,
          orderflowTab: nextTab,
        }))
      }
      onEvaluateTrades={() => void controls.handleEvaluateTrades()}
      onCancelTrade={(plId) => void controls.handleCancelTrade(plId)}
      onCancelVenueOrder={(acctId, ordId, sym) =>
        void orderActions.handleCancelVenueOrder(acctId, ordId, sym)
      }
      onCancelAllVenueOrders={
        session.isActiveVenueApi
          ? venueActions.handleCancelAllVenueOrders
          : undefined
      }
      onUpdateIsolatedMargin={
        session.isActiveVenueApi
          ? venueActions.handleUpdateIsolatedMargin
          : undefined
      }
      onScheduleHyperliquidCancel={
        session.isActiveVenueApi
          ? venueActions.handleScheduleHyperliquidCancel
          : undefined
      }
      onCloseVenuePosition={venueActions.handleCloseVenuePosition}
      onReverseVenuePosition={venueActions.handleReverseVenuePosition}
      onLimitPartialClose={controls.handleLimitPartialClose}
      rightDockTab={session.rightDock.tab}
      rightDockOpen={session.rightDock.open}
      onSelectRightDockTab={tradeAccountData.toggleRightDockTab}
      onToggleRightDockOpen={() =>
        session.setRightDock((prev) => ({ ...prev, open: !prev.open }))
      }
      wsStore={tradeLayout.wsStore}
      onSetLayout={chartTiles.setLayout}
      onSetLayoutPreset={(nextPreset) => {
        session.update({ layoutPreset: nextPreset });
        tradeLayout.setConfig((prev) =>
          prev.freeform ? { ...prev, freeform: false } : prev,
        );
      }}
      onSetFreeform={(enabled) =>
        tradeLayout.setConfig((prev) =>
          Boolean(prev.freeform) === enabled
            ? prev
            : { ...prev, freeform: enabled },
        )
      }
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
      onApplyTemplate={(tplId) => {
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
      onOpenDataApis={() => session.navigate("data/exchanges")}
      mainnetLiveEnabled={session.mainnetLiveEnabled}
      mainnetLiveForbidden={session.mainnetLiveForbidden}
      onEnableWalletLive={controls.handleEnableSelectedWalletLive}
      onRefreshTasks={() => void catalogs.refreshTradingTasks()}
      onOpenTasksWorkspace={model.openTasksWorkspace}
      onOpenStrategies={() => session.navigate("strategies")}
      onOpenJournal={() => session.navigate("journal")}
      onOpenNews={() => session.navigate("news/intel")}
      venueFills={session.venueFills}
      venueFunding={session.venueFunding}
      venueTwapFills={session.venueTwapFills}
      venueTwapStates={session.venueTwapStates}
      dmsExpiresAtMs={session.hlDmsExpiresAtMs}
      onOpenHlFunding={
        session.selectedVenueAccount?.accountType === "hyperliquid_api"
          ? (tab) => session.setHlFundingModalTab(tab)
          : undefined
      }
      onBottomDockTabChange={(tab) => session.setActiveBottomDockTab(tab)}
      onModifyVenueOrder={orderActions.handleModifyVenueOrder}
      onCancelAllOrders={orderActions.handleCancelAllOrders}
      onEditPositionTPSL={orderActions.handleEditPositionTPSL}
      onCancelTwapOrder={orderActions.handleCancelTwapOrder}
      onInstantSellSolanaToken={swapActions.handleInstantSellSolanaToken}
      onPickPrice={(price, side) => {
        tradeAccountData.openRightDockTab("trade");
        session.setPrefillPrice({ price, side, nonce: Date.now() });
        session.broadcastBusRef.current?.post({
          type: "pick_price",
          price,
          side,
          venue: chartTiles.activeTile?.venue,
          symbol: chartTiles.activeTile?.symbol,
        });
      }}
      onQuickSide={(side, price) => {
        tradeAccountData.openRightDockTab("trade");
        if (price && price > 0) {
          session.setPrefillPrice({ price, side, nonce: Date.now() });
        } else {
          session.setPrefillSide({ side, nonce: Date.now() });
        }
        session.qtyInputRef.current?.focus();
      }}
      onPrefillBracketOrder={(plan) => {
        tradeAccountData.openRightDockTab("trade");
        session.setPrefillBracket({ ...plan, nonce: Date.now() });
        session.qtyInputRef.current?.focus();
      }}
      onNotifyBanner={(msg) => session.setTradeNotice(msg)}
      backtestOverlay={session.backtestOverlay}
      onClearBacktestOverlay={() => session.setBacktestOverlay(null)}
      journalReplayOverlay={session.journalReplayOverlay}
      onClearJournalReplayOverlay={() => session.setJournalReplayOverlay(null)}
      onSelectSolanaChartToken={chartTiles.handleSelectSolanaChartToken}
      onQuickSellSolanaToken={(mint, pct) => {
        tradeAccountData.openRightDockTab("trade");
        session.setQuickSellPreset({ mint, pct, nonce: Date.now() });
      }}
      onToggleSolanaTrigger={(id, st) =>
        void swapActions.handleToggleSolanaTrigger(id, st)
      }
      onCancelSolanaTrigger={(id) =>
        void swapActions.handleCancelSolanaTrigger(id)
      }
      onDeleteSolanaTrigger={(id) =>
        void swapActions.handleDeleteSolanaTrigger(id)
      }
      onReconcileSolanaTriggers={() =>
        void swapActions.handleReconcileSolanaTriggers()
      }
      onClosePaperPosition={(posId, qty) =>
        void controls.handleClosePaperPosition(posId, qty)
      }
      onReversePaperPosition={(posId) =>
        void controls.handleReversePaperPosition(posId)
      }
      onUpdatePaperAccount={controls.handleUpdatePaperAccount}
      onResetPaperAccount={controls.handleResetPaperAccount}
      onBotAction={(bId, act) => void controls.handleBotAction(bId, act)}
      onDeleteBot={(bId) => void controls.handleDeleteBot(bId)}
      onOpenIndicators={() => session.navigate("strategies/indicators")}
      onOpenWorkflowGrid={() => session.navigate("strategies")}
      onOpenUploadData={(tgt) => session.setUploadModalTarget(tgt)}
      onOpenCopilotChat={(title, prompt) =>
        session.launchChatPrompt({
          profileId: session.agents.profileId || "trading-analyst",
          title,
          prompt,
        })
      }
      onAddOrFocusPane={terminalLayout.handleAddOrFocusPane}
      onAccountChange={(nextId) => session.setSelectedAccountId(nextId)}
      onManageWallets={() =>
        session.navigate(
          session.selectedAccountId.startsWith("venue:") ||
            (!session.selectedAccountId.startsWith("@wallet:") &&
              (chartTiles.activeTile?.venue === "hyperliquid" ||
                chartTiles.activeTile?.venue === "lighter"))
            ? "wallets/api"
            : "wallets/solana",
        )
      }
      onClearJupiterQuote={() => {}}
      onSubmitTrade={(req) => void orderActions.handleSubmitTrade(req)}
      onQuoteJupiterSwap={(req) => swapActions.handleQuoteJupiterSwap(req)}
      onExecuteJupiterSwap={(req) =>
        void swapActions.handleExecuteJupiterSwap(req)
      }
      onBatchSolanaSwap={swapActions.handleBatchSolanaSwap}
      onCreateSolanaTrigger={(req) =>
        swapActions.handleCreateSolanaTrigger(req)
      }
      onUpdateHyperliquidLeverage={
        session.isActiveVenueApi
          ? venueActions.handleUpdateHyperliquidLeverage
          : undefined
      }
      onApproveBuilderFee={
        session.selectedVenueAccount?.accountType === "hyperliquid_api"
          ? venueActions.handleApproveBuilderFee
          : undefined
      }
      onChangeLighterTier={
        session.selectedVenueAccount?.accountType === "lighter_api"
          ? venueActions.handleChangeLighterTier
          : undefined
      }
      onApproveLighterIntegrator={
        session.selectedVenueAccount?.accountType === "lighter_api"
          ? venueActions.handleApproveLighterIntegrator
          : undefined
      }
      onSubmitHyperliquidBatch={
        session.isActiveVenueApi
          ? venueActions.handleSubmitHyperliquidBatch
          : undefined
      }
      onSubmitHyperliquidTwap={
        session.isActiveVenueApi
          ? venueActions.handleSubmitHyperliquidTwap
          : undefined
      }
    />
  );
}
