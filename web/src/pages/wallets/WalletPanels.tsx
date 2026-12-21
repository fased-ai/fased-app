import type { WalletSession } from "./useWalletSession";
import type { WalletData } from "./useWalletData";
import type { WalletControls } from "./useWalletControls";
import { Plus, Wallet } from "../../icons";
import { setTradeSolanaHandoff } from "../../trade-engine";
import {
  quoteWalletJupiterSwap,
  renameWallet,
  renameWalletCluster,
  scanReclaimRent,
} from "../../wallets";
import { AllWalletsOverview } from "../../components/wallets/AllWalletsOverview";
import { WalletUsageApisPanel } from "../../components/wallets/WalletUsageApisPanel";
import { EvmWalletsPanel } from "../../components/wallets/EvmWalletsPanel";
import { VenueAccountsPanel } from "../../components/wallets/VenueAccountsPanel";
import { WalletClusterDetailPanel } from "../../components/wallets/WalletClusterDetailPanel";
import { WalletDetailPanel } from "../../components/wallets/WalletDetailPanel";
import {
  ALL_WALLETS_ID,
  WalletSidebar,
} from "../../components/wallets/WalletSidebar";
import { WalletWatchPanel } from "../../components/wallets/WalletWatchPanel";
export function WalletPanels({
  session,
  walletData,
  controls,
}: {
  session: WalletSession;
  walletData: WalletData;
  controls: WalletControls;
}) {
  const { selectedCluster, selected } = session;
  return (
    <>
      <div className="wt-wallets-body">
        {session.walletSection === "usage" ? (
          <WalletUsageApisPanel
            core={session.core}
            runWithStepUp={controls.stepUp.runWithStepUp}
            onOpenDataHub={() => session.navigate("data/solana")}
            onError={session.setError}
            onNotice={session.setNotice}
            t={session.t}
          />
        ) : session.walletSection === "watch" ? (
          <section className="wt-wmain" aria-label={session.t("Watch")}>
            <WalletWatchPanel
              core={session.core}
              items={session.watchedWallets}
              busy={session.busy}
              t={session.t}
              onChanged={session.setWatchedWallets}
              onSwapTokenMint={(mint) => {
                session.setSwapOutputMint(mint);
                session.setActiveTab("swap");
                session.selectWalletSection("solana");
              }}
              onError={session.setError}
              onNotice={session.setNotice}
            />
          </section>
        ) : session.walletSection === "api" ? (
          <VenueAccountsPanel
            core={session.core}
            accounts={session.venueAccounts}
            t={session.t}
            runWithStepUp={controls.stepUp.runWithStepUp}
            onChanged={session.setVenueAccounts}
            onError={session.setError}
            onNotice={session.setNotice}
            onOpenBridge={(acct) =>
              session.setBridgeModal({
                open: true,
                account: acct ?? null,
              })
            }
          />
        ) : session.walletSection === "evm" ? (
          <EvmWalletsPanel
            core={session.core}
            wallets={session.evmWallets}
            defaultRpc={session.evmDefaultRpc}
            addressBook={session.addressBook}
            runWithStepUp={controls.stepUp.runWithStepUp}
            busy={session.busy}
            setBusy={session.setBusy}
            setError={session.setError}
            setNotice={session.setNotice}
            onReload={walletData.loadEvmWallets}
            onOpenDefaultRpc={() => session.setEvmDefaultRpcOpen(true)}
            t={session.t}
          />
        ) : (
          <div
            className={`wt-wlayout${controls.hasThreeCols ? " is-3col" : ""}`}
          >
            <WalletSidebar
              wallets={session.wallets}
              clusters={session.clusters}
              selectedId={
                session.viewingAll ? ALL_WALLETS_ID : (selected?.id ?? "")
              }
              balances={session.balances}
              busy={session.busy}
              securityPosture={session.securityPosture}
              ownerPasswordSet={session.ownerPasswordSet}
              vaultLocked={controls.vaultLocked}
              t={session.t}
              onSelect={(id) => {
                session.setSelectedId(id);
                session.setError("");
                session.setNotice("");
              }}
              onOpenNew={() =>
                session.setCreateModal({
                  open: true,
                  tab: "create",
                  role: "mining",
                  createdWallet: null,
                })
              }
              onRefreshAll={() => void walletData.refreshAllBalances()}
              onRegisterPasskey={() =>
                void controls.stepUp.handleRegisterPasskey()
              }
              onOpenPasswordSetup={controls.stepUp.openPasswordSetup}
            />

            {session.viewingAll ? (
              <section
                className="wt-wmain"
                aria-label={session.t("Selected wallet")}
              >
                <AllWalletsOverview
                  wallets={session.wallets}
                  balances={session.balances}
                  polymarketUsd={session.polymarketUsd}
                  t={session.t}
                  onSelectWallet={(id) => {
                    session.setSelectedId(id);
                    session.setActiveTab("tokens");
                  }}
                  onOpenNew={() =>
                    session.setCreateModal({
                      open: true,
                      tab: "create",
                      role: "mining",
                      createdWallet: null,
                    })
                  }
                />
              </section>
            ) : selectedCluster ? (
              <WalletClusterDetailPanel
                cluster={selectedCluster}
                wallets={session.wallets}
                balances={session.balances}
                vaultLocked={controls.vaultLocked}
                busy={session.busy}
                t={session.t}
                onSelectWallet={(id) => {
                  session.setSelectedId(id);
                  session.setActiveTab("tokens");
                }}
                onDeriveWallet={() =>
                  void controls.actions.handleDeriveClusterWallet(
                    selectedCluster,
                  )
                }
                onRenameCluster={async (id, nextName) => {
                  session.setBusy(true);
                  session.setError("");
                  try {
                    const res = await renameWalletCluster(
                      session.core,
                      id,
                      nextName,
                    );
                    session.setClusters((prev) =>
                      prev.map((c) => (c.id === id ? res.cluster : c)),
                    );
                    session.setNotice(session.t("Cluster renamed"));
                  } catch (err) {
                    const msg =
                      err instanceof Error
                        ? err.message
                        : session.t("Failed to rename cluster");
                    session.setError(msg);
                    throw err;
                  } finally {
                    session.setBusy(false);
                  }
                }}
                onOpenBackup={() =>
                  session.setClusterRecoveryModal({
                    open: true,
                    mode: "export",
                    cluster: selectedCluster,
                  })
                }
                onToggleFreeze={() =>
                  void controls.actions.handleToggleClusterFreeze(
                    selectedCluster,
                  )
                }
                onOpenBatchTab={(tab) =>
                  session.setBatchOpsState({
                    open: true,
                    tab,
                    clusterId: selectedCluster.id,
                  })
                }
              />
            ) : !selected ? (
              <section
                className="wt-wmain"
                aria-label={session.t("Selected wallet")}
              >
                <div className="wt-wpanel wt-wempty-hero">
                  <Wallet size={28} aria-hidden="true" />
                  <h2>{session.t("Create your first wallet")}</h2>
                  <div className="wt-wempty-actions">
                    <button
                      type="button"
                      className="wt-btn-rose-sm"
                      onClick={() =>
                        session.setCreateModal({
                          open: true,
                          tab: "create",
                          role: "mining",
                          createdWallet: null,
                        })
                      }
                    >
                      <Plus size={14} aria-hidden="true" />
                      <span>{session.t("Create Wallet")}</span>
                    </button>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      onClick={() =>
                        session.setCreateModal({
                          open: true,
                          tab: "watch",
                          role: "watch",
                          createdWallet: null,
                        })
                      }
                    >
                      {session.t("Watch Address")}
                    </button>
                  </div>
                </div>
              </section>
            ) : (
              <WalletDetailPanel
                selected={selected}
                wallets={session.wallets}
                defaultRpc={session.defaultRpc}
                selBalance={controls.selBalance}
                activeTab={session.activeTab}
                setActiveTab={session.setActiveTab}
                reviews={session.reviews}
                ledger={session.ledger}
                audit={session.audit}
                history={session.history}
                agents={session.agents.profiles.map((p) => ({
                  id: p.id,
                  name: p.name,
                }))}
                vaultLocked={controls.vaultLocked}
                busy={session.busy}
                copiedAddress={controls.actions.copiedAddress}
                t={session.t}
                onCopyAddress={controls.actions.copyAddress}
                onRefreshBalance={(w) =>
                  walletData.refreshWalletBalance(w, false, true)
                }
                onRefreshHistory={(id) => walletData.loadHistory(id, true)}
                onToggleFreeze={controls.actions.handleToggleFreeze}
                onRenameWallet={async (id, nextName) => {
                  session.setBusy(true);
                  session.setError("");
                  try {
                    const res = await renameWallet(session.core, id, nextName);
                    session.setWallets((prev) =>
                      prev.map((w) => (w.id === id ? res.wallet : w)),
                    );
                    session.setNotice(session.t("Wallet renamed"));
                  } catch (err) {
                    const msg =
                      err instanceof Error
                        ? err.message
                        : session.t("Failed to rename wallet");
                    session.setError(msg);
                    throw err;
                  } finally {
                    session.setBusy(false);
                  }
                }}
                onOpenBackup={() => {
                  session.setBackupResult(null);
                  session.setBackupOpen(true);
                }}
                onOpenReceive={() => session.setReceiveOpen(true)}
                onOpenSendModal={(mode, mint, decimals) =>
                  session.setSendModal({
                    open: true,
                    mode,
                    mint,
                    decimals,
                  })
                }
                onOpenGlobalRpc={() => session.setGlobalRpcOpen(true)}
                onSaveMining={(draft) =>
                  controls.actions.saveMiningSettings(selected, draft)
                }
                onActivateMining={() =>
                  controls.actions.activateMiningDefaults(selected)
                }
                onActivateTrading={(perTx, daily) =>
                  controls.actions.activateTradingDefaults(
                    selected,
                    perTx,
                    daily,
                  )
                }
                onSaveConnections={(next) =>
                  controls.actions.saveConnections(selected, next)
                }
                onSavePolicy={(pol) =>
                  controls.actions.savePolicy(selected, pol)
                }
                onSaveRpc={controls.actions.handleSaveRpc}
                onResetToDefaultRpc={controls.actions.handleResetWalletRpc}
                onPlanSweep={controls.actions.handlePlanSweep}
                onPrepareSweep={controls.actions.handlePrepareSweep}
                onFetchRemovalPreflight={
                  controls.actions.handleFetchRemovalPreflight
                }
                onDrainWallet={controls.actions.handleDrainWallet}
                onArchiveWallet={controls.actions.handleArchiveWallet}
                onUnarchiveWallet={controls.actions.handleUnarchiveWallet}
                onDeleteWallet={controls.actions.handleDeleteWallet}
                onExecuteReview={controls.actions.handleExecuteReview}
                onFetchSwapQuote={async (req) => {
                  session.setBusy(true);
                  session.setError("");
                  try {
                    return await quoteWalletJupiterSwap(
                      session.core,
                      selected.id,
                      {
                        ...req,
                        prepareReview: false,
                      },
                    );
                  } finally {
                    session.setBusy(false);
                  }
                }}
                onPrepareSwap={async (req) => {
                  session.setBusy(true);
                  session.setError("");
                  try {
                    const res = await quoteWalletJupiterSwap(
                      session.core,
                      selected.id,
                      {
                        ...req,
                        prepareReview: true,
                      },
                    );
                    await walletData.loadActivity(selected.id);
                    return res;
                  } finally {
                    session.setBusy(false);
                  }
                }}
                onCheckStatus={controls.actions.handleCheckStatus}
                onNavigate={(dest) => session.navigate(dest)}
                onHandoffTradeToken={(mint, symbol) => {
                  setTradeSolanaHandoff({
                    walletId: selected.id,
                    walletHandle: selected.handle,
                    mint,
                    symbol,
                  });
                  session.navigate("trade");
                }}
                externalSwapOutputMint={session.swapOutputMint}
                onReclaimRent={async () => {
                  session.setBusy(true);
                  session.setError("");
                  session.setNotice("");
                  try {
                    const scan = await scanReclaimRent(session.core, {
                      walletIds: [selected.id],
                      execute: false,
                    });
                    const count = scan.reclaimableAccounts ?? 0;
                    if (count <= 0) {
                      session.setNotice(
                        session.t("No empty token accounts to reclaim"),
                      );
                      return;
                    }
                    await controls.stepUp.runWithStepUp(
                      "execute-batch",
                      "*",
                      async (tok) => {
                        const execRes = await scanReclaimRent(
                          session.core,
                          { walletIds: [selected.id], execute: true },
                          tok,
                        );
                        await walletData.refreshWalletBalance(
                          selected,
                          true,
                          true,
                        );
                        session.setNotice(
                          `${session.t("Reclaimed")} ${execRes.totalRentSol || "0"} SOL (${execRes.closedCount ?? 0} ${session.t("accounts")})`,
                        );
                      },
                    );
                  } catch (err) {
                    session.setError(
                      err instanceof Error
                        ? err.message
                        : session.t("Reclaim rent failed"),
                    );
                  } finally {
                    session.setBusy(false);
                  }
                }}
              />
            )}
          </div>
        )}
      </div>
    </>
  );
}
