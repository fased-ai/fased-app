import { lazy, Suspense } from "react";
import type { SwapActions } from "./useSwapActions";
import type { TradeSession } from "./useTradeSession";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeAccountData } from "./useTradeAccountData";
import { StepUpModal } from "../../components/wallets/StepUpModal";
import { HyperliquidFundingModal } from "../../components/wallets/HyperliquidFundingModal";
import { SimulationDiffCard } from "../../components/wallets/SimulationDiffCard";
import { VaultUnlockModal } from "../../components/wallets/VaultUnlockModal";
import { X } from "../../icons";
import { candleSeriesCache } from "../../market-data";
import {
  createTaskWorkflow,
  createUniversalTask,
  saveTaskGraph,
  type TaskWorkflowRequest,
} from "../../tasks";
import { HistoricalUploadModal } from "../../components/trade/HistoricalUploadModal";

const TaskComposerModal = lazy(() =>
  import("../TaskComposerModal").then((m) => ({
    default: m.TaskComposerModal,
  })),
);

export function TradeDialogs({
  swapActions,
  session,
  catalogs,
  tradeAccountData,
}: {
  swapActions: SwapActions;
  session: TradeSession;
  catalogs: TradeCatalogs;
  tradeAccountData: TradeAccountData;
}) {
  const { selectedVenueAccount } = session;
  return (
    <>
      {session.pendingSwapReview?.quote.review && (
        <div
          className="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label={session.t("Swap Simulation Preview")}
          data-testid="trade-swap-review-modal"
          onClick={() => session.setPendingSwapReview(null)}
        >
          <div
            className="modal-card trd-swap-review-card"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="modal-head">
              <h3>{session.t("Swap Simulation Preview")}</h3>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={session.t("Close")}
                onClick={() => session.setPendingSwapReview(null)}
              >
                <X size={14} aria-hidden="true" />
              </button>
            </div>
            <div className="modal-body" style={{ display: "grid", gap: 10 }}>
              <SimulationDiffCard
                review={session.pendingSwapReview.quote.review}
                t={session.t}
              />
              <div className="wt-sim-deltas">
                {session.pendingSwapReview.summary.map((row) => (
                  <div key={row.label} className="wt-sim-delta-row">
                    <span className="wt-wmeta-note">{row.label}</span>
                    <strong className={row.mono ? "f-mono" : undefined}>
                      {row.value}
                    </strong>
                  </div>
                ))}
              </div>
            </div>
            <div className="modal-foot">
              <button
                type="button"
                className="secondary"
                onClick={() => session.setPendingSwapReview(null)}
              >
                {session.t("Cancel")}
              </button>
              <button
                type="button"
                className="primary"
                data-testid="trade-swap-review-confirm"
                disabled={session.tradeBusy}
                onClick={() =>
                  void swapActions.handleConfirmPendingSwapReview()
                }
              >
                {session.t("Approve & Sign")}
              </button>
            </div>
          </div>
        </div>
      )}

      {session.hlFundingModalTab && selectedVenueAccount && (
        <HyperliquidFundingModal
          core={session.core}
          account={selectedVenueAccount}
          initialTab={session.hlFundingModalTab}
          runWithStepUp={async (action, walletId, summary, fn) => {
            let result: Awaited<ReturnType<typeof fn>> | null = null;
            const ok = await session.stepUp.runWithStepUp(
              action,
              walletId,
              async (tok) => {
                result = await fn(tok);
              },
              undefined,
              undefined,
              summary,
            );
            return ok ? result : null;
          }}
          onCompleted={(msg) => {
            session.setTradeNotice(msg);
            void tradeAccountData.refreshVenueAccountState(
              selectedVenueAccount.id,
              session.activeHlVault,
            );
          }}
          onClose={() => session.setHlFundingModalTab(null)}
        />
      )}

      <StepUpModal
        mode={session.stepUp.stepUpMode}
        summary={session.stepUp.stepUpSummary}
        technicalDetails={session.stepUp.stepUpTechDetails}
        technicalDetailsLabel={session.t("Technical details")}
        titleOverride={
          session.stepUp.stepUpMode === "step_up"
            ? session.t("Authorization")
            : undefined
        }
        passwordLabelOverride={
          session.stepUp.stepUpMode === "step_up"
            ? session.t("Confirm Owner Password")
            : undefined
        }
        submitLabelOverride={
          session.stepUp.stepUpMode === "step_up"
            ? session.t("Approve & Execute")
            : undefined
        }
        error={session.stepUp.stepUpError}
        password={session.stepUp.stepUpPassword}
        confirmPassword={session.stepUp.stepUpPasswordConfirm}
        securityPosture={null}
        passkeyEnabled={session.passkeyEnabled}
        busy={session.tradeBusy}
        t={session.t}
        onPasswordChange={(val) => {
          session.stepUp.setStepUpPassword(val);
          if (session.stepUp.stepUpError) session.stepUp.setStepUpError("");
        }}
        onConfirmPasswordChange={(val) => {
          session.stepUp.setStepUpPasswordConfirm(val);
          if (session.stepUp.stepUpError) session.stepUp.setStepUpError("");
        }}
        onSubmit={(e) => void session.stepUp.handleSubmitStepUp(e)}
        onSubmitPasskey={() => void session.stepUp.handleSubmitPasskeyStepUp()}
        onClose={session.stepUp.closeStepUpModal}
      />

      {session.vaultUnlockModal.open && (
        <VaultUnlockModal
          core={session.core}
          passkeyEnabled={session.passkeyEnabled}
          t={session.t}
          onClose={() =>
            session.setVaultUnlockModal({ open: false, retry: null })
          }
          onUnlocked={async () => {
            const retry = session.vaultUnlockModal.retry;
            session.setVaultUnlockModal({ open: false, retry: null });
            session.setTradeError("");
            session.setTradeNotice(session.t("Signer vault unlocked."));
            if (retry) {
              await retry();
            }
          }}
        />
      )}
      {session.uploadModalTarget && (
        <HistoricalUploadModal
          initialVenue={session.uploadModalTarget.venue}
          initialSymbol={session.uploadModalTarget.symbol}
          initialInterval={session.uploadModalTarget.interval}
          onClose={() => session.setUploadModalTarget(null)}
          onUploaded={(res) => {
            candleSeriesCache.invalidatePrefix(`${res.venue}|`);
            session.setRefreshNonce((n) => n + 1);
            session.setUploadModalTarget(null);
            session.setTradeNotice(
              `${session.t("Imported")} ${res.barCount} ${res.venue.toUpperCase()} ${res.symbol} (${res.interval})`,
            );
          }}
        />
      )}
      {session.taskComposerDraft && (
        <Suspense fallback={null}>
          <TaskComposerModal
            initialMode="single"
            initialDraft={session.taskComposerDraft}
            libraries={session.taskLibraries}
            internalWallets={session.solanaWallets}
            walletClusters={session.taskClusters}
            evmWallets={session.taskEvmWallets}
            venueAccounts={session.venueAccounts}
            onClose={() => session.setTaskComposerDraft(null)}
            onCreateTask={async (input) => {
              const { workflowGraph, ...createPayload } = input;
              const created = await createUniversalTask(
                session.core,
                createPayload,
              );
              if (workflowGraph && workflowGraph.nodes.length > 0) {
                await saveTaskGraph(session.core, created.id, workflowGraph);
              }
              session.setTaskComposerDraft(null);
              void catalogs.refreshTradingTasks();
              session.setTradeNotice(`${session.t("Saved")}: ${created.name}`);
            }}
            onCreateWorkflow={async (req: TaskWorkflowRequest) => {
              const res = await createTaskWorkflow(session.core, req);
              session.setTaskComposerDraft(null);
              void catalogs.refreshTradingTasks();
              session.setTradeNotice(
                `${session.t("Saved")}: ${res.rootTask.name}`,
              );
            }}
          />
        </Suspense>
      )}
      {session.walletPickerModal}
    </>
  );
}
