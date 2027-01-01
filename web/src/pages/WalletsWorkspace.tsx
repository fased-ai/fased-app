import { HeliusProvider } from "../components/wallets/HeliusSettings";
import { useWalletSession } from "./wallets/useWalletSession";
import { useWalletData } from "./wallets/useWalletData";
import { WalletToolbar } from "./wallets/WalletToolbar";
import { WalletPanels } from "./wallets/WalletPanels";
import { useWalletControls } from "./wallets/useWalletControls";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import { EvmDefaultRpcModal } from "../components/wallets/EvmWalletsPanel";
import { VaultUnlockModal } from "../components/wallets/VaultUnlockModal";
import { WalletModals } from "../components/wallets/WalletModals";
import { rpcProviderLabel } from "../components/wallets/wallet-helpers";
import "../wallets.css";
export function WalletsWorkspace() {
  return (
    <HeliusProvider>
      <WalletContent />
    </HeliusProvider>
  );
}
function WalletContent() {
  const session = useWalletSession();
  const walletData = useWalletData(session);
  const controls = useWalletControls(walletData, session);
  return (
    <div className="wallet-workspace">
      <div className="wt-wallets-root wt-pane-shell">
        <h1 className="sr-only">{session.t("Wallets")}</h1>

        <WalletToolbar session={session} controls={controls} />

        <WalletPanels
          session={session}
          walletData={walletData}
          controls={controls}
        />

        <WorkspaceTelemetry
          left={
            <>
              <StatusDotRail
                items={[
                  {
                    id: "signer",
                    label: session.t("Signer"),
                    tone: controls.vaultLocked
                      ? "warn"
                      : session.securityPosture
                        ? "ok"
                        : "danger",
                    tooltip: `${session.t("Signer")} · ${
                      controls.vaultLocked
                        ? session.t("Vault locked")
                        : session.securityPosture
                          ? session.t("Ready")
                          : session.t("Offline")
                    }`,
                    alertText: controls.vaultLocked
                      ? session.t("Vault locked")
                      : undefined,
                    onClick: () => session.openSettingsModal("diagnostics"),
                  },
                  {
                    id: "solana-rpc",
                    label: session.t("RPC"),
                    tone: (
                      session.walletSection === "evm"
                        ? session.evmDefaultRpc?.configured
                        : session.defaultRpc?.configured
                    )
                      ? "ok"
                      : "warn",
                    tooltip: `${session.t("RPC")} · ${
                      session.walletSection === "evm"
                        ? session.evmDefaultRpc?.configured
                          ? `${rpcProviderLabel(session.evmDefaultRpc.host)} (${session.evmDefaultRpc.networkName})`
                          : session.t("Not configured")
                        : session.defaultRpc?.configured
                          ? rpcProviderLabel(session.defaultRpc.host)
                          : session.t("Not configured")
                    }`,
                    alertText: (
                      session.walletSection === "evm"
                        ? session.evmDefaultRpc?.configured
                        : session.defaultRpc?.configured
                    )
                      ? undefined
                      : session.t("RPC unconfigured"),
                    onClick: () => session.navigate("wallets/usage"),
                  },
                ]}
              />
              <span className="wt-tbar-item f-mono">
                {session.t("Wallets")}{" "}
                <b>
                  {session.walletSection === "evm"
                    ? session.evmWallets.length
                    : session.wallets.length}
                </b>
              </span>
              {controls.hlAccounts.length > 0 && (
                <span className="wt-tbar-item f-mono">
                  {session.t("API Wallets")} <b>{controls.hlAccounts.length}</b>
                </span>
              )}
            </>
          }
          right={
            <span className="wt-tbar-item f-mono">
              <b>{controls.totalSol.toFixed(4)} SOL</b>
            </span>
          }
        />

        <WalletModals
          core={session.core}
          wallets={session.wallets}
          clusters={session.clusters}
          selected={session.selected}
          selBalance={controls.selBalance}
          addressBook={session.addressBook}
          setAddressBook={session.setAddressBook}
          defaultRpc={session.defaultRpc}
          securityPosture={session.securityPosture}
          busy={session.busy}
          setBusy={session.setBusy}
          setError={session.setError}
          t={session.t}
          globalRpcOpen={session.globalRpcOpen}
          setGlobalRpcOpen={session.setGlobalRpcOpen}
          createModal={session.createModal}
          setCreateModal={session.setCreateModal}
          receiveOpen={session.receiveOpen}
          setReceiveOpen={session.setReceiveOpen}
          sendModal={session.sendModal}
          setSendModal={session.setSendModal}
          backupOpen={session.backupOpen}
          setBackupOpen={session.setBackupOpen}
          backupResult={session.backupResult}
          addressBookOpen={session.addressBookOpen}
          setAddressBookOpen={session.setAddressBookOpen}
          bridgeModal={session.bridgeModal}
          setBridgeModal={session.setBridgeModal}
          createClusterOpen={session.createClusterOpen}
          setCreateClusterOpen={session.setCreateClusterOpen}
          clusterRecoveryModal={session.clusterRecoveryModal}
          setClusterRecoveryModal={session.setClusterRecoveryModal}
          batchOpsOpen={session.batchOpsState.open}
          batchOpsTab={session.batchOpsState.tab}
          batchOpsClusterId={session.batchOpsState.clusterId}
          setBatchOpsOpen={(v) =>
            session.setBatchOpsState((prev) => ({ ...prev, open: v }))
          }
          pendingLoosen={controls.actions.pendingLoosen}
          setPendingLoosen={controls.actions.setPendingLoosen}
          stepUp={controls.stepUp}
          loadActivity={walletData.loadActivity}
          refreshAllBalances={walletData.refreshAllBalances}
          onSaveDefaultRpc={controls.actions.handleSaveDefaultRpc}
          onCreateNative={controls.actions.handleCreateNative}
          onAttachExternal={controls.actions.handleAttachExternal}
          onRestoreBackup={controls.actions.handleRestoreBackup}
          onActivateMining={controls.actions.activateMiningDefaults}
          onActivateTrading={(w) => controls.actions.activateTradingDefaults(w)}
          onExecuteReview={controls.actions.handleExecuteReview}
          onExportBackup={controls.actions.handleExportBackup}
          onCreateCluster={controls.actions.handleCreateCluster}
          onExportClusterRecovery={controls.actions.handleExportClusterRecovery}
          onPreviewClusterRecovery={
            controls.actions.handlePreviewClusterRecovery
          }
          onImportClusterRecovery={controls.actions.handleImportClusterRecovery}
          onRunBatchDisperse={controls.actions.handleRunBatchDisperse}
          onRunBatchConsolidate={controls.actions.handleRunBatchConsolidate}
        />

        {session.evmDefaultRpcOpen && (
          <EvmDefaultRpcModal
            defaultRpc={session.evmDefaultRpc}
            busy={session.busy}
            runWithStepUp={controls.stepUp.runWithStepUp}
            core={session.core}
            onSaved={async (rpc) => {
              session.setEvmDefaultRpc(rpc);
              session.setNotice(session.t("Default EVM RPC updated"));
              await walletData.loadEvmWallets();
            }}
            onClose={() => session.setEvmDefaultRpcOpen(false)}
            t={session.t}
          />
        )}

        {session.vaultUnlockModal.open && (
          <VaultUnlockModal
            core={session.core}
            status={session.vaultLockStatus}
            passkeyEnabled={Boolean(session.securityPosture?.passkeyEnabled)}
            t={session.t}
            onClose={() =>
              session.setVaultUnlockModal({ open: false, retry: null })
            }
            onUnlocked={async () => {
              const retry = session.vaultUnlockModal.retry;
              session.setVaultUnlockModal({ open: false, retry: null });
              session.setError("");
              session.setNotice(session.t("Signer vault unlocked."));
              session.pushNotification({
                source: "wallets",
                eventKey: "signer",
                tone: "success",
                sound: "fill",
                title: session.t("Signer vault unlocked."),
                actionRoute: "wallets/security",
                dedupeKey: "wallets:signer:unlocked",
              });
              await walletData.loadWallets();
              if (retry) {
                await retry();
              }
            }}
          />
        )}
      </div>
    </div>
  );
}
