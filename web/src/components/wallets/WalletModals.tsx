import type { Dispatch, SetStateAction } from "react";
import type { EVMWallet } from "../../evm-wallets";
import {
  checkAddressPoisoning,
  preparePrivateSend,
  prepareSolanaBridge,
  prepareWalletReview,
  quotePrivateSend,
  quoteSolanaBridge,
  quoteWalletJupiterSwap,
  savePrivateSendConfig,
  scanReclaimRent,
  type AddressBookEntry,
  type ApprovalMode,
  type BatchConsolidateResponse,
  type BatchDisperseResponse,
  type CoreRequestOnly,
  type PanicEvacuateResponse,
  type PrivateSendConfig,
  type RawKeyExport,
  type RentReclaimResponse,
  type SolanaBridgeChain,
  type SolanaWallet,
  type VenueAccountPublic,
  type WalletBalanceResult,
  type WalletCluster,
  type WalletReview,
  type WalletRole,
  type WalletRPCStatus,
  type WalletSecurityPosture,
} from "../../wallets";
import { AddressBookModal } from "./AddressBookModal";
import { BackupModal } from "./BackupModal";
import { BatchOpsModal } from "./BatchOpsModal";
import type { BatchModalTab } from "./WalletClusterDetailPanel";
import { ClusterRecoveryModal } from "./ClusterRecoveryModal";
import { CreateClusterModal } from "./CreateClusterModal";
import { CreateWalletModal, type CreateModalTab } from "./CreateWalletModal";
import type { RpcClusterChoice } from "./wallet-helpers";
import { EvacuateVaultModal } from "./EvacuateVaultModal";
import { ExportPrivateKeyModal } from "./ExportPrivateKeyModal";
import { GlobalRpcModal } from "./GlobalRpcModal";
import { HyperliquidBridgeModal } from "./HyperliquidBridgeModal";
import { ReceiveModal } from "./ReceiveModal";
import { SendSwapModal, type SendSwapMode } from "./SendSwapModal";
import { ConfirmLimitIncreaseModal, StepUpModal } from "./StepUpModal";
import type { RunWithStepUpFn } from "./useWalletActions";
import type { useWalletStepUp } from "./useWalletStepUp";

export function WalletModals({
  core,
  wallets,
  evmWallets = [],
  clusters,
  selected,
  selBalance,
  addressBook,
  setAddressBook,
  defaultRpc,
  securityPosture,
  rawKeyExportAllowed,
  busy,
  setBusy,
  setError,
  t,
  globalRpcOpen,
  setGlobalRpcOpen,
  createModal,
  setCreateModal,
  receiveOpen,
  setReceiveOpen,
  sendModal,
  setSendModal,
  exportKeyOpen,
  setExportKeyOpen,
  revealedKey,
  setRevealedKey,
  backupOpen,
  setBackupOpen,
  backupResult,
  addressBookOpen,
  setAddressBookOpen,
  bridgeModal,
  setBridgeModal,
  panicOpen,
  setPanicOpen,
  createClusterOpen,
  setCreateClusterOpen,
  clusterRecoveryModal,
  setClusterRecoveryModal,
  batchOpsOpen,
  batchOpsTab,
  batchOpsClusterId,
  setBatchOpsOpen,
  pendingLoosen,
  setPendingLoosen,
  stepUp,
  loadActivity,
  refreshAllBalances,
  onSaveDefaultRpc,
  onCreateNative,
  onAttachExternal,
  onRestoreBackup,
  onActivateMining,
  onActivateTrading,
  onExecuteReview,
  onRevealPrivateKey,
  onExportBackup,
  onRunPanic,
  onCreateCluster,
  onExportClusterRecovery,
  onImportClusterRecovery,
  onRunBatchDisperse,
  onRunBatchConsolidate,
}: {
  core: CoreRequestOnly;
  wallets: SolanaWallet[];
  evmWallets?: EVMWallet[];
  clusters: WalletCluster[];
  selected: SolanaWallet | null;
  selBalance?: WalletBalanceResult;
  addressBook: AddressBookEntry[];
  setAddressBook: Dispatch<SetStateAction<AddressBookEntry[]>>;
  defaultRpc: WalletRPCStatus | null;
  securityPosture: WalletSecurityPosture | null;
  rawKeyExportAllowed: boolean;
  busy: boolean;
  setBusy: (v: boolean) => void;
  setError: (v: string) => void;
  t: (key: string) => string;
  globalRpcOpen: boolean;
  setGlobalRpcOpen: (v: boolean) => void;
  createModal: {
    open: boolean;
    tab: CreateModalTab;
    role: WalletRole;
    cluster?: RpcClusterChoice;
    createdWallet: SolanaWallet | null;
  };
  setCreateModal: Dispatch<
    SetStateAction<{
      open: boolean;
      tab: CreateModalTab;
      role: WalletRole;
      cluster?: RpcClusterChoice;
      createdWallet: SolanaWallet | null;
    }>
  >;
  receiveOpen: boolean;
  setReceiveOpen: (v: boolean) => void;
  sendModal: {
    open: boolean;
    mode: SendSwapMode;
    mint: string;
    decimals: string;
    bridgeChain?: SolanaBridgeChain;
    bridgeDest?: string;
  };
  setSendModal: Dispatch<
    SetStateAction<{
      open: boolean;
      mode: SendSwapMode;
      mint: string;
      decimals: string;
      bridgeChain?: SolanaBridgeChain;
      bridgeDest?: string;
    }>
  >;
  exportKeyOpen: boolean;
  setExportKeyOpen: (v: boolean) => void;
  revealedKey: RawKeyExport | null;
  setRevealedKey: (v: RawKeyExport | null) => void;
  backupOpen: boolean;
  setBackupOpen: (v: boolean) => void;
  backupResult: { fingerprint: string; filename: string } | null;
  addressBookOpen: boolean;
  setAddressBookOpen: (v: boolean) => void;
  bridgeModal: { open: boolean; account?: VenueAccountPublic | null };
  setBridgeModal: Dispatch<
    SetStateAction<{ open: boolean; account?: VenueAccountPublic | null }>
  >;
  panicOpen: boolean;
  setPanicOpen: (v: boolean) => void;
  createClusterOpen: boolean;
  setCreateClusterOpen: (v: boolean) => void;
  clusterRecoveryModal: {
    open: boolean;
    mode: "export" | "import";
    cluster: WalletCluster | null;
    result?: { archive: unknown; fingerprint: string } | null;
  };
  setClusterRecoveryModal: Dispatch<
    SetStateAction<{
      open: boolean;
      mode: "export" | "import";
      cluster: WalletCluster | null;
      result?: { archive: unknown; fingerprint: string } | null;
    }>
  >;
  batchOpsOpen: boolean;
  batchOpsTab?: BatchModalTab;
  batchOpsClusterId?: string;
  setBatchOpsOpen: (v: boolean) => void;
  pendingLoosen: {
    summaryRows: { label: string; value: string }[];
    run: () => Promise<void>;
  } | null;
  setPendingLoosen: Dispatch<
    SetStateAction<{
      summaryRows: { label: string; value: string }[];
      run: () => Promise<void>;
    } | null>
  >;
  stepUp: ReturnType<typeof useWalletStepUp> & {
    runWithStepUp: RunWithStepUpFn;
  };
  loadActivity: (walletId: string) => Promise<void>;
  refreshAllBalances: () => Promise<void>;
  onSaveDefaultRpc: (
    primaryUrl: string,
    fallbackUrl: string,
  ) => Promise<boolean>;
  onCreateNative: (req: {
    name: string;
    role: WalletRole;
    rpcUrl: string;
  }) => Promise<SolanaWallet | null>;
  onAttachExternal: (req: {
    custody: "watch_only";
    name: string;
    role: WalletRole;
    publicKey: string;
    rpcUrl: string;
  }) => Promise<SolanaWallet | null>;
  onRestoreBackup: (req: {
    archive: unknown;
    passphrase: string;
    name: string;
    rpcUrl: string;
  }) => Promise<SolanaWallet | null>;
  onActivateMining: (target: SolanaWallet) => Promise<void>;
  onActivateTrading: (target: SolanaWallet) => Promise<void>;
  onExecuteReview: (rev: WalletReview) => Promise<boolean>;
  onRevealPrivateKey: () => Promise<void>;
  onExportBackup: (passphrase: string) => Promise<void>;
  onRunPanic: (req: {
    destinationVault: string;
    dryRun: boolean;
    reason?: string;
  }) => Promise<PanicEvacuateResponse | null>;
  onCreateCluster: (req: {
    name: string;
    count: number;
    role: WalletRole;
    maxPerTxSol?: string;
    maxDailySol?: string;
    approvalMode?: ApprovalMode;
  }) => Promise<boolean>;
  onExportClusterRecovery: (
    cluster: WalletCluster,
    passphrase: string,
  ) => Promise<{ archive: unknown; fingerprint: string } | null>;
  onImportClusterRecovery: (req: {
    archive: unknown;
    passphrase: string;
    name?: string;
    count?: number;
    role?: WalletRole;
  }) => Promise<boolean>;
  onRunBatchDisperse: (req: {
    sourceWalletId: string;
    clusterId?: string;
    targetWalletIds?: string[];
    mode: "equal" | "custom" | "smart_top_up";
    totalSol?: string;
    targetBalanceSol?: string;
    customAmountsSol?: Record<string, string>;
    dryRun: boolean;
  }) => Promise<BatchDisperseResponse | null>;
  onRunBatchConsolidate: (req: {
    clusterId?: string;
    sourceWalletIds?: string[];
    destinationVault: string;
    keepReserveSol?: string;
    includeTokens?: boolean;
    dryRun: boolean;
  }) => Promise<BatchConsolidateResponse | null>;
}) {
  return (
    <>
      {globalRpcOpen && (
        <GlobalRpcModal
          core={core}
          defaultRpc={defaultRpc}
          busy={busy}
          runWithStepUp={stepUp.runWithStepUp}
          t={t}
          onSave={onSaveDefaultRpc}
          onClose={() => setGlobalRpcOpen(false)}
        />
      )}

      {createModal.open && (
        <CreateWalletModal
          initialTab={createModal.tab}
          initialRole={createModal.role}
          initialCluster={createModal.cluster}
          defaultRpc={defaultRpc}
          createdWallet={createModal.createdWallet}
          busy={busy}
          t={t}
          onClose={() =>
            setCreateModal((p) => ({
              ...p,
              open: false,
              createdWallet: null,
            }))
          }
          onCreateNative={onCreateNative}
          onAttachExternal={onAttachExternal}
          onRestoreBackup={onRestoreBackup}
          onActivateMining={onActivateMining}
          onActivateTrading={onActivateTrading}
          onOpenCreateCluster={() => setCreateClusterOpen(true)}
          onOpenImportCluster={() =>
            setClusterRecoveryModal({
              open: true,
              mode: "import",
              cluster: null,
              result: null,
            })
          }
        />
      )}

      {receiveOpen && selected && (
        <ReceiveModal
          wallet={selected}
          t={t}
          onClose={() => setReceiveOpen(false)}
        />
      )}

      {sendModal.open && selected && (
        <SendSwapModal
          wallet={selected}
          wallets={wallets}
          evmWallets={evmWallets}
          addressBook={addressBook}
          balance={selBalance}
          initialMode={sendModal.mode}
          initialMint={sendModal.mint}
          initialDecimals={sendModal.decimals}
          initialBridgeChain={sendModal.bridgeChain}
          initialBridgeDest={sendModal.bridgeDest}
          busy={busy}
          t={t}
          onClose={() => setSendModal((p) => ({ ...p, open: false }))}
          onCheckAddress={(addr) => checkAddressPoisoning(core, addr)}
          onPrepareSend={async (req) => {
            setBusy(true);
            setError("");
            try {
              const res = await prepareWalletReview(core, selected.id, req);
              await loadActivity(selected.id);
              return res.review;
            } finally {
              setBusy(false);
            }
          }}
          onQuotePrivateSend={async (req) => {
            setBusy(true);
            setError("");
            try {
              return await quotePrivateSend(core, {
                sourceWalletId: selected.id,
                ...req,
              });
            } finally {
              setBusy(false);
            }
          }}
          onPreparePrivateSend={async (req) => {
            setBusy(true);
            setError("");
            try {
              const res = await preparePrivateSend(core, {
                sourceWalletId: selected.id,
                ...req,
              });
              await loadActivity(selected.id);
              return res.review;
            } finally {
              setBusy(false);
            }
          }}
          onQuoteBridge={async (req) => {
            setBusy(true);
            setError("");
            try {
              return await quoteSolanaBridge(core, {
                sourceWalletId: selected.id,
                ...req,
              });
            } finally {
              setBusy(false);
            }
          }}
          onPrepareBridge={async (req) => {
            setBusy(true);
            setError("");
            try {
              const res = await prepareSolanaBridge(core, {
                sourceWalletId: selected.id,
                ...req,
              });
              await loadActivity(selected.id);
              return res.review;
            } finally {
              setBusy(false);
            }
          }}
          onFetchSwapQuote={async (req) => {
            setBusy(true);
            setError("");
            try {
              return await quoteWalletJupiterSwap(core, selected.id, {
                ...req,
                prepareReview: false,
              });
            } finally {
              setBusy(false);
            }
          }}
          onSaveRocketXKey={async (apiKey) => {
            let saved: PrivateSendConfig | null = null;
            await stepUp.runWithStepUp(
              "rpc",
              "private-send-config",
              async (tok) => {
                saved = await savePrivateSendConfig(core, apiKey, tok);
              },
            );
            return saved;
          }}
          onPrepareSwap={async (req) => {
            setBusy(true);
            setError("");
            try {
              const res = await quoteWalletJupiterSwap(core, selected.id, {
                ...req,
                prepareReview: true,
              });
              await loadActivity(selected.id);
              return res;
            } finally {
              setBusy(false);
            }
          }}
          onExecuteReview={onExecuteReview}
        />
      )}

      {exportKeyOpen && selected && rawKeyExportAllowed && (
        <ExportPrivateKeyModal
          wallet={selected}
          revealed={revealedKey}
          busy={busy}
          t={t}
          onRequestReveal={onRevealPrivateKey}
          onClose={() => {
            setRevealedKey(null);
            setExportKeyOpen(false);
          }}
        />
      )}

      {backupOpen && selected && (
        <BackupModal
          wallet={selected}
          busy={busy}
          result={backupResult}
          t={t}
          onExport={onExportBackup}
          onClose={() => setBackupOpen(false)}
        />
      )}

      {pendingLoosen && selected && (
        <ConfirmLimitIncreaseModal
          wallet={selected}
          summaryRows={pendingLoosen.summaryRows}
          busy={busy}
          t={t}
          onConfirm={() => void pendingLoosen.run()}
          onClose={() => setPendingLoosen(null)}
        />
      )}

      {addressBookOpen && (
        <AddressBookModal
          core={core}
          entries={addressBook}
          t={t}
          onChanged={setAddressBook}
          onClose={() => setAddressBookOpen(false)}
        />
      )}

      {bridgeModal.open && (
        <HyperliquidBridgeModal
          core={core}
          wallets={wallets}
          defaultAccount={bridgeModal.account}
          t={t}
          onExecuteReview={onExecuteReview}
          onClose={() => setBridgeModal({ open: false, account: null })}
        />
      )}

      {panicOpen && (
        <EvacuateVaultModal
          wallets={wallets}
          busy={busy}
          t={t}
          onRunPanic={onRunPanic}
          onClose={() => setPanicOpen(false)}
        />
      )}

      {createClusterOpen && (
        <CreateClusterModal
          busy={busy}
          t={t}
          onCreateCluster={onCreateCluster}
          onClose={() => setCreateClusterOpen(false)}
        />
      )}

      {clusterRecoveryModal.open && (
        <ClusterRecoveryModal
          mode={clusterRecoveryModal.mode}
          cluster={clusterRecoveryModal.cluster}
          exportResult={clusterRecoveryModal.result ?? null}
          busy={busy}
          t={t}
          onExportRecovery={onExportClusterRecovery}
          onImportRecovery={onImportClusterRecovery}
          onClose={() =>
            setClusterRecoveryModal({
              open: false,
              mode: "export",
              cluster: null,
              result: null,
            })
          }
        />
      )}

      {batchOpsOpen && (
        <BatchOpsModal
          core={core}
          wallets={wallets}
          clusters={clusters}
          initialTab={batchOpsTab}
          initialClusterId={batchOpsClusterId}
          busy={busy}
          t={t}
          onRunDisperse={onRunBatchDisperse}
          onRunConsolidate={onRunBatchConsolidate}
          onExecuteReclaimRent={async (req) => {
            let out: RentReclaimResponse | null = null;
            setBusy(true);
            setError("");
            try {
              await stepUp.runWithStepUp(
                "execute-batch",
                "*",
                async (stepUpToken) => {
                  out = await scanReclaimRent(
                    core,
                    { ...req, execute: true },
                    stepUpToken,
                  );
                  await refreshAllBalances();
                },
                undefined,
                undefined,
                [
                  {
                    label: t("Action"),
                    value: t("Close empty accounts & reclaim SOL"),
                  },
                ],
              );
              return out;
            } finally {
              setBusy(false);
            }
          }}
          onOpenEvacuate={() => setPanicOpen(true)}
          onClose={() => setBatchOpsOpen(false)}
        />
      )}

      <StepUpModal
        mode={stepUp.stepUpMode}
        summary={stepUp.stepUpSummary}
        error={stepUp.stepUpError}
        password={stepUp.stepUpPassword}
        confirmPassword={stepUp.stepUpPasswordConfirm}
        securityPosture={securityPosture}
        busy={busy}
        t={t}
        onPasswordChange={(val) => {
          stepUp.setStepUpPassword(val);
          if (stepUp.stepUpError) stepUp.setStepUpError("");
        }}
        onConfirmPasswordChange={(val) => {
          stepUp.setStepUpPasswordConfirm(val);
          if (stepUp.stepUpError) stepUp.setStepUpError("");
        }}
        onSubmit={(e) => void stepUp.handleSubmitStepUp(e)}
        onSubmitPasskey={() => void stepUp.handleSubmitPasskeyStepUp()}
        onClose={stepUp.closeStepUpModal}
      />
    </>
  );
}
