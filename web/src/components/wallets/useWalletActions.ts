import { useState, type Dispatch, type SetStateAction } from "react";
import { mapWithConcurrency } from "../../lib/rpc-pace";
import { updateMiningPolicy } from "../../wen-mining";
import {
  archiveWallet,
  attachExternalWallet,
  createNativeWallet,
  createWalletCluster,
  deleteWallet,
  deriveClusterWallet,
  drainWallet,
  executeNativeWalletReview,
  exportClusterRecovery,
  exportEncryptedBackup,
  exportRawPrivateKey,
  exportTaxCSV,
  fetchWalletRemovalPreflight,
  importClusterRecovery,
  planWalletSweep,
  prepareWalletSweep,
  reconcileWalletLedger,
  restoreEncryptedBackup,
  runBatchConsolidate,
  runBatchDisperse,
  runPanicEvacuate,
  setWalletClusterFreeze,
  setWalletFreeze,
  unarchiveWallet,
  updateDefaultSolanaRPC,
  updateWalletConnections,
  updateWalletPolicy,
  updateWalletRPC,
  type ApprovalMode,
  type BatchConsolidateResponse,
  type BatchDisperseResponse,
  type CoreRequestOnly,
  type LedgerEntry,
  type PanicEvacuateResponse,
  type RawKeyExport,
  type SolanaWallet,
  type SweepPlan,
  type WalletCluster,
  type WalletConnections,
  type WalletPolicy,
  type WalletRemovalPreflight,
  type WalletReview,
  type WalletRole,
  type WalletRPCStatus,
} from "../../wallets";
import type { CreateModalTab } from "./CreateWalletModal";
import type { MiningDraft } from "./WalletOverviewTab";
import {
  buildTradingActivationConnections,
  buildTradingActivationPolicy,
  defaultLimitsForRole,
  miningSetupMessage,
  formatSolFromLamports,
  normalizeClusterChoice,
  operationLabel,
  resolveRecipientLabel,
  rpcProviderLabel,
  solToLamportsString,
  type RpcClusterChoice,
} from "./wallet-helpers";

export type WalletDetailTab =
  "tokens" | "swap" | "portfolio" | "activity" | "safety";

export type RunWithStepUpFn = (
  action: string,
  walletId: string,
  fn: (stepUpToken?: string) => Promise<void>,
  initialToken?: string,
  bindingDigest?: string,
  summary?: { label: string; value: string; mono?: boolean }[],
) => Promise<boolean>;

export function useWalletActions({
  core,
  wallets,
  selected,
  setBusy,
  setError,
  setNotice,
  setSelectedId,
  setActiveTab,
  setCreateModal,
  setDefaultRpc,
  setGlobalRpcOpen,
  setBackupResult,
  setRevealedKey,
  setClusters,
  setCreateClusterOpen,
  setClusterRecoveryModal,
  loadWallets,
  loadActivity,
  refreshWalletBalance,
  refreshAllBalances,
  runWithStepUp,
  t,
}: {
  core: CoreRequestOnly;
  wallets: SolanaWallet[];
  selected: SolanaWallet | null;
  setBusy: (v: boolean) => void;
  setError: (v: string) => void;
  setNotice: (v: string) => void;
  setSelectedId: Dispatch<SetStateAction<string>>;
  setActiveTab: Dispatch<SetStateAction<WalletDetailTab>>;
  setCreateModal: Dispatch<
    SetStateAction<{
      open: boolean;
      tab: CreateModalTab;
      role: WalletRole;
      cluster?: RpcClusterChoice;
      createdWallet: SolanaWallet | null;
    }>
  >;
  setDefaultRpc: (v: WalletRPCStatus | null) => void;
  setGlobalRpcOpen: (v: boolean) => void;
  setBackupResult: (
    v: { fingerprint: string; filename: string } | null,
  ) => void;
  setRevealedKey: (v: RawKeyExport | null) => void;
  setClusters: Dispatch<SetStateAction<WalletCluster[]>>;
  setCreateClusterOpen: (v: boolean) => void;
  setClusterRecoveryModal: Dispatch<
    SetStateAction<{
      open: boolean;
      mode: "export" | "import";
      cluster: WalletCluster | null;
      result?: { archive: unknown; fingerprint: string } | null;
    }>
  >;
  loadWallets: () => Promise<SolanaWallet[]>;
  loadActivity: (walletId: string) => Promise<void>;
  refreshWalletBalance: (
    w: SolanaWallet,
    silent?: boolean,
    force?: boolean,
  ) => Promise<void>;
  refreshAllBalances: () => Promise<void>;
  runWithStepUp: RunWithStepUpFn;
  t: (key: string) => string;
}) {
  const [copiedAddress, setCopiedAddress] = useState(false);
  const [pendingLoosen, setPendingLoosen] = useState<{
    summaryRows: { label: string; value: string }[];
    run: () => Promise<void>;
  } | null>(null);

  async function handleCreateNative(req: {
    name: string;
    role: WalletRole;
    rpcUrl: string;
    maxPerTxSol?: string;
    maxDailySol?: string;
  }): Promise<SolanaWallet | null> {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const defaults = defaultLimitsForRole(req.role);
      const perTxSol = req.maxPerTxSol?.trim() || defaults.perTxSol;
      const dailySol = req.maxDailySol?.trim() || defaults.dailySol;
      const maxPerTxLamports =
        req.role === "vault" ? 0 : Number(solToLamportsString(perTxSol)) || 0;
      const maxDailyLamports =
        req.role === "vault" ? 0 : Number(solToLamportsString(dailySol)) || 0;
      const res = await createNativeWallet(core, {
        name: req.name,
        role: req.role,
        rpcUrl: req.rpcUrl,
        readyDefaults: true,
        maxPerTxLamports,
        maxDailyLamports,
      });
      const created = res.wallet;
      setSelectedId(created.id);
      setActiveTab("tokens");
      setNotice(
        res.miningActivationPending
          ? `${created.name} created. ${miningSetupMessage(created)}`
          : `${created.name} ready`,
      );
      setCreateModal((p) => ({ ...p, open: false, createdWallet: null }));
      await loadWallets();
      return created;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not create wallet");
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function handleAttachExternal(req: {
    custody: "watch_only";
    name: string;
    role: WalletRole;
    publicKey: string;
    rpcUrl: string;
  }): Promise<SolanaWallet | null> {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await attachExternalWallet(core, req);
      setSelectedId(res.wallet.id);
      setActiveTab("tokens");
      setNotice(`${res.wallet.name} added`);
      await loadWallets();
      return res.wallet;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not attach wallet");
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function handleRestoreBackup(req: {
    archive: unknown;
    passphrase: string;
    name: string;
    rpcUrl: string;
  }): Promise<SolanaWallet | null> {
    setBusy(true);
    setError("");
    setNotice("");
    let restored: SolanaWallet | null = null;
    try {
      await runWithStepUp("restore", "*", async (stepUp) => {
        const res = await restoreEncryptedBackup(core, req, stepUp);
        restored = res.wallet;
        setSelectedId(res.wallet.id);
        setActiveTab("tokens");
        setCreateModal((p) => ({ ...p, open: false, createdWallet: null }));
        setNotice(`${res.wallet.name} restored`);
        await loadWallets();
      });
      return restored;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Restore failed");
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function saveMiningSettings(
    target: SolanaWallet,
    draft: MiningDraft,
    confirmLoosen = false,
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    const cluster = normalizeClusterChoice(target.rpc.cluster);
    const roundSolNum = Math.max(0.01, Number(draft.maxPerRoundSol) || 0.5);
    const perRoundLamports = solToLamportsString(draft.maxPerRoundSol || "0.5");
    const dailyLamports = solToLamportsString(draft.maxDailySol || "5");
    const approvalMode: ApprovalMode = "bounded_auto";
    const autoApproveMaxUsd = Math.max(250, Math.round(roundSolNum * 1000));
    const autoConfirmManual = true;
    try {
      await runWithStepUp(
        "policy",
        target.id,
        async (stepUp) => {
          await updateMiningPolicy(
            core,
            {
              walletId: target.id,
              approvalMode,
              autoApproveMaxUsd,
              autoConfirmManual,
              maxPerTxLamports: perRoundLamports,
              maxDailyLamports: dailyLamports,
              mining: {
                cluster,
                maxSolPerRoundLamports: perRoundLamports,
                maxDailySolLamports: dailyLamports,
                allowedStrategies:
                  target.policy.mining?.allowedStrategies ?? [],
                autoClaim: draft.autoClaim,
                allowPasswordlessSessions:
                  cluster === "devnet" &&
                  target.policy.mining?.allowPasswordlessSessions,
                autoStakeWensat: Boolean(draft.autoStakeWensat),
                allowFallbackCrank: Boolean(draft.allowFallbackCrank),
                allowMainnet:
                  cluster === "mainnet-beta"
                    ? Boolean(target.policy.mining?.allowMainnet)
                    : false,
              },
              confirmLoosen: confirmLoosen || Boolean(stepUp),
              expectedPolicyHash: target.policy.policyHash,
            },
            stepUp,
          );
          setPendingLoosen(null);
          setCreateModal((p) =>
            p.createdWallet?.id === target.id
              ? { ...p, open: false, createdWallet: null }
              : p,
          );
          setNotice(t("Mining limits saved"));
          await loadWallets();
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: target.name },
          {
            label: t("Limits"),
            value: `${draft.maxPerRoundSol} SOL / round · ${draft.maxDailySol} SOL / day`,
          },
        ],
      );
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : "Could not update mining settings";
      if (!confirmLoosen && msg.toLowerCase().includes("confirmation")) {
        setPendingLoosen({
          summaryRows: [
            {
              label: t("Max SOL / Round"),
              value: `${draft.maxPerRoundSol} SOL`,
            },
            {
              label: t("Max SOL / Day"),
              value: `${draft.maxDailySol} SOL`,
            },
          ],
          run: () => saveMiningSettings(target, draft, true),
        });
      } else {
        setError(msg);
      }
    } finally {
      setBusy(false);
    }
  }

  async function activateMiningDefaults(
    target: SolanaWallet,
    maxPerRoundSol = "0.5",
    maxDailySol = "5",
  ) {
    await saveMiningSettings(
      target,
      {
        maxPerRoundSol,
        maxDailySol,
        autoClaim: true,
        autoStakeWensat: false,
        allowFallbackCrank: false,
      },
      true,
    );
  }

  async function savePolicy(
    target: SolanaWallet,
    nextPolicy: WalletPolicy,
    confirmLoosen = false,
    afterSave?: () => Promise<void>,
    nextConnections?: WalletConnections,
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp(
        "policy",
        target.id,
        async (stepUp) => {
          await updateWalletPolicy(
            core,
            target.id,
            {
              policy: nextPolicy,
              ...(nextConnections ? { connections: nextConnections } : {}),
              confirmLoosen: confirmLoosen || Boolean(stepUp),
              expectedPolicyHash: target.policy.policyHash,
            },
            stepUp,
          );
          setPendingLoosen(null);
          setCreateModal((p) =>
            p.createdWallet?.id === target.id
              ? { ...p, open: false, createdWallet: null }
              : p,
          );
          setNotice(nextConnections ? `${target.name} ready` : "Limits saved");
          await loadWallets();
          if (afterSave) {
            await afterSave();
          }
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: target.name },
          {
            label: t("Limits"),
            value: `${formatSolFromLamports(nextPolicy.solCap.maxPerTxRaw)} / ${formatSolFromLamports(nextPolicy.solCap.maxDailyRaw)} SOL`,
          },
          ...(nextPolicy.mining?.allowPasswordlessSessions !==
          target.policy.mining?.allowPasswordlessSessions
            ? [
                {
                  label: t("Devnet mining schedules"),
                  value: nextPolicy.mining?.allowPasswordlessSessions
                    ? t("Allow without password within wallet limits")
                    : t("Require owner confirmation"),
                },
              ]
            : []),
        ],
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Could not save limits";
      if (!confirmLoosen && msg.toLowerCase().includes("confirmation")) {
        setPendingLoosen({
          summaryRows: [
            {
              label: t("Max per trade (SOL)"),
              value: `${formatSolFromLamports(nextPolicy.solCap.maxPerTxRaw)} SOL`,
            },
            {
              label: t("Daily limit (SOL)"),
              value: `${formatSolFromLamports(nextPolicy.solCap.maxDailyRaw)} SOL`,
            },
          ],
          run: () =>
            savePolicy(target, nextPolicy, true, afterSave, nextConnections),
        });
      } else {
        setError(msg);
      }
    } finally {
      setBusy(false);
    }
  }

  async function saveConnections(
    target: SolanaWallet,
    nextConnections: WalletConnections,
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp("connections", target.id, async (stepUp) => {
        await updateWalletConnections(core, target.id, nextConnections, stepUp);
        setCreateModal((p) =>
          p.createdWallet?.id === target.id
            ? { ...p, open: false, createdWallet: null }
            : p,
        );
        setNotice("Connections saved");
        await loadWallets();
      });
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not save connections",
      );
    } finally {
      setBusy(false);
    }
  }

  async function activateTradingDefaults(
    target: SolanaWallet,
    perTxSol?: string,
    dailySol?: string,
  ) {
    const nextPolicy = buildTradingActivationPolicy(target, perTxSol, dailySol);
    const nextConns = buildTradingActivationConnections(target);
    await savePolicy(target, nextPolicy, true, undefined, nextConns);
  }

  async function handleSaveDefaultRpc(
    primaryUrl: string,
    fallbackUrl: string,
  ): Promise<boolean> {
    setBusy(true);
    setError("");
    setNotice("");
    let saved = false;
    try {
      await runWithStepUp(
        "rpc",
        "default",
        async (stepUp) => {
          const res = await updateDefaultSolanaRPC(
            core,
            primaryUrl,
            fallbackUrl,
            stepUp,
          );
          saved = true;
          setDefaultRpc(res.defaultRpc);
          setGlobalRpcOpen(false);
          setNotice(
            `Solana RPC updated (${rpcProviderLabel(res.defaultRpc.host)})`,
          );
          const list = await loadWallets();
          const refreshTargets = list.filter(
            (w) => w.rpc.usingDefaultRpc && w.rpc.configured,
          );
          if (refreshTargets.length > 0) {
            void mapWithConcurrency(
              refreshTargets,
              2,
              (w) => refreshWalletBalance(w, true),
              { minWaveDelayMs: 550 },
            );
          }
        },
        undefined,
        undefined,
        [
          { label: t("Scope"), value: t("All wallets") },
          { label: t("Action"), value: t("Solana RPC") },
        ],
      );
      return saved;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not update Solana RPC",
      );
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleResetWalletRpc(): Promise<boolean> {
    if (!selected) return false;
    setBusy(true);
    setError("");
    setNotice("");
    let saved = false;
    try {
      await runWithStepUp(
        "rpc",
        selected.id,
        async (stepUp) => {
          const res = await updateWalletRPC(core, selected.id, "", "", stepUp);
          saved = true;
          setNotice(
            `${selected.name} → ${t("Default RPC")} (${rpcProviderLabel(res.wallet.rpc.host)})`,
          );
          await loadWallets();
          await refreshWalletBalance(res.wallet, true);
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: selected.name },
          { label: t("Action"), value: t("Use default RPC") },
        ],
      );
      return saved;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not update RPC");
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveRpc(
    primaryUrl: string,
    fallbackUrl: string,
  ): Promise<boolean> {
    if (!selected) return false;
    setBusy(true);
    setError("");
    setNotice("");
    let saved = false;
    try {
      await runWithStepUp(
        "rpc",
        selected.id,
        async (stepUp) => {
          const res = await updateWalletRPC(
            core,
            selected.id,
            primaryUrl,
            fallbackUrl,
            stepUp,
          );
          saved = true;
          setNotice(`RPC updated (${rpcProviderLabel(res.wallet.rpc.host)})`);
          await loadWallets();
          await refreshWalletBalance(res.wallet, true);
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: selected.name },
          { label: t("Action"), value: t("Update RPC") },
        ],
      );
      return saved;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not update RPC");
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleFreeze() {
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    const willFreeze = !selected.policy.frozen;
    try {
      if (willFreeze) {
        await setWalletFreeze(core, selected.id, true, "Owner freeze");
        setNotice(`${selected.name} frozen`);
        await loadWallets();
      } else {
        await runWithStepUp("unfreeze", selected.id, async (stepUp) => {
          await setWalletFreeze(core, selected.id, false, "", stepUp);
          setNotice(`${selected.name} unfrozen`);
          await loadWallets();
        });
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not update freeze");
    } finally {
      setBusy(false);
    }
  }

  async function handleFetchRemovalPreflight(
    walletId: string,
  ): Promise<WalletRemovalPreflight | null> {
    if (!walletId) return null;
    try {
      const res = await fetchWalletRemovalPreflight(core, walletId);
      return res.preflight;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not check wallet status"),
      );
      return null;
    }
  }

  async function handleDrainWallet(
    target: SolanaWallet,
  ): Promise<WalletRemovalPreflight | null> {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await drainWallet(core, target.id);
      setNotice(t("Wallet set to draining"));
      await loadWallets();
      return res.preflight;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not retire wallet"),
      );
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function handleArchiveWallet(target: SolanaWallet): Promise<boolean> {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await archiveWallet(core, target.id);
      setNotice(`${target.name} archived`);
      await loadWallets();
      return true;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not archive wallet"),
      );
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleUnarchiveWallet(target: SolanaWallet): Promise<boolean> {
    setBusy(true);
    setError("");
    setNotice("");
    let ok = false;
    try {
      await runWithStepUp("policy", target.id, async (stepUp) => {
        await unarchiveWallet(core, target.id, stepUp);
        ok = true;
        setNotice(`${target.name} restored`);
        await loadWallets();
      });
      return ok;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not restore wallet"),
      );
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteWallet(
    ackFundedDelete = false,
    removalDigest?: string,
  ) {
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp(
        "delete",
        selected.id,
        async (stepUp) => {
          await deleteWallet(core, selected.id, stepUp, ackFundedDelete);
          setNotice(`${selected.name} removed`);
          await loadWallets();
        },
        undefined,
        removalDigest,
        [
          { label: "Wallet", value: selected.name },
          { label: "Address", value: selected.publicKey, mono: true },
        ],
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not remove wallet");
    } finally {
      setBusy(false);
    }
  }

  async function handleExportBackup(passphrase: string) {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp("backup", selected.id, async (stepUp) => {
        const res = await exportEncryptedBackup(
          core,
          selected.id,
          passphrase,
          stepUp,
        );
        const blob = new Blob([JSON.stringify(res.archive, null, 2)], {
          type: "application/json",
        });
        const url = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = url;
        a.download = res.filename;
        a.click();
        URL.revokeObjectURL(url);
        setBackupResult({
          fingerprint: res.fingerprint,
          filename: res.filename,
        });
        await loadActivity(selected.id);
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Backup failed");
    } finally {
      setBusy(false);
    }
  }

  async function handleRevealPrivateKey(): Promise<void> {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp(
        "export-raw-key",
        selected.id,
        async (stepUp) => {
          const out = await exportRawPrivateKey(
            core,
            selected.id,
            true,
            stepUp,
          );
          setRevealedKey(out);
          await loadActivity(selected.id);
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: selected.name },
          { label: t("Action"), value: t("Reveal Private Key") },
        ],
      );
    } finally {
      setBusy(false);
    }
  }

  async function handlePlanSweep(): Promise<SweepPlan | null> {
    if (!selected) return null;
    setBusy(true);
    setError("");
    try {
      return await planWalletSweep(core, selected.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not preview sweep");
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function handlePrepareSweep() {
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await prepareWalletSweep(core, selected.id);
      await loadActivity(selected.id);
      setActiveTab("activity");
      setNotice(
        `${res.reviews.length} sweep transaction${res.reviews.length === 1 ? "" : "s"} prepared for review`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not prepare sweep");
    } finally {
      setBusy(false);
    }
  }

  async function handleExecuteReview(rev: WalletReview): Promise<boolean> {
    const target = wallets.find((w) => w.id === rev.walletId) ?? selected;
    if (!target) return false;
    if (!rev.simulationOk) {
      setError(rev.simulationError || "Simulation failed");
      return false;
    }
    setBusy(true);
    setError("");
    setNotice("");
    const summary: { label: string; value: string; mono?: boolean }[] = [
      { label: t("Wallet"), value: target.name },
      { label: t("Action"), value: operationLabel(rev.operation) },
      {
        label: t("Recipient"),
        value: resolveRecipientLabel(rev.destination, wallets),
      },
      {
        label: t("Amount"),
        value: `${rev.amountHuman} ${rev.symbol || "SOL"}`,
      },
      {
        label: t("Network fee"),
        value: `~${formatSolFromLamports(rev.estimatedFeeLamports)} SOL`,
        mono: true,
      },
    ];
    try {
      return await runWithStepUp(
        "execute",
        target.id,
        async (stepUp) => {
          await executeNativeWalletReview(core, target.id, rev.id, stepUp);
          setNotice("Transaction submitted");
          await Promise.all([
            loadWallets(),
            loadActivity(target.id),
            refreshWalletBalance(target, true, true),
          ]);
        },
        undefined,
        rev.txDigest,
        summary,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Transaction failed");
      await loadActivity(target.id);
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleCheckStatus(entry: LedgerEntry) {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      const out = await reconcileWalletLedger(core, selected.id, entry.id);
      setNotice(`Status updated: ${out.entry.state}`);
      await Promise.all([loadWallets(), loadActivity(selected.id)]);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Status check failed");
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateCluster(req: {
    name: string;
    count: number;
    role: WalletRole;
    maxPerTxSol?: string;
    maxDailySol?: string;
    approvalMode?: ApprovalMode;
  }): Promise<boolean> {
    setBusy(true);
    setError("");
    let ok = false;
    try {
      await runWithStepUp(
        "wallet-create",
        "*",
        async (stepUp) => {
          const res = await createWalletCluster(core, req, stepUp);
          setClusters((prev) => [...prev, res.cluster]);
          setCreateClusterOpen(false);
          setNotice(`${res.cluster.name} (${res.wallets.length}) created`);
          await loadWallets();
          ok = true;
        },
        undefined,
        undefined,
        [
          { label: t("Cluster"), value: req.name },
          { label: t("Wallets"), value: String(req.count) },
        ],
      );
      return ok;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not create wallet cluster",
      );
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleDeriveClusterWallet(cluster: WalletCluster) {
    setBusy(true);
    setError("");
    try {
      await runWithStepUp(
        "wallet-create",
        "*",
        async (stepUp) => {
          const res = await deriveClusterWallet(core, cluster.id, {}, stepUp);
          setClusters((prev) =>
            prev.map((c) => (c.id === cluster.id ? res.cluster : c)),
          );
          setSelectedId(`cluster:${cluster.id}`);
          setNotice(
            `${res.wallet.name} derived (${res.wallet.derivationPath})`,
          );
          await loadWallets();
        },
        undefined,
        undefined,
        [
          { label: t("Cluster"), value: cluster.name },
          { label: t("Action"), value: t("Derive next child wallet") },
        ],
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not derive cluster wallet",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleExportClusterRecovery(
    cluster: WalletCluster,
    passphrase: string,
  ): Promise<{ archive: unknown; fingerprint: string } | null> {
    setBusy(true);
    setError("");
    let out: { archive: unknown; fingerprint: string } | null = null;
    try {
      await runWithStepUp(
        "backup",
        cluster.hdRootId || cluster.id,
        async (stepUp) => {
          const res = await exportClusterRecovery(
            core,
            cluster.id,
            passphrase,
            stepUp,
          );
          const blob = new Blob([JSON.stringify(res.archive, null, 2)], {
            type: "application/json",
          });
          const url = URL.createObjectURL(blob);
          const a = document.createElement("a");
          a.href = url;
          a.download = `${cluster.id}-hd-recovery.json`;
          a.click();
          URL.revokeObjectURL(url);
          out = res;
          setClusterRecoveryModal((prev) => ({ ...prev, result: res }));
          setNotice(t("Cluster recovery backup downloaded"));
        },
        undefined,
        undefined,
        [
          { label: t("Cluster"), value: cluster.name },
          { label: t("Action"), value: t("Cluster Recovery Backup") },
        ],
      );
      return out;
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : "Could not export cluster recovery",
      );
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function handleImportClusterRecovery(req: {
    archive: unknown;
    passphrase: string;
    name?: string;
    count?: number;
    role?: WalletRole;
  }): Promise<boolean> {
    setBusy(true);
    setError("");
    let ok = false;
    try {
      await runWithStepUp(
        "restore",
        "*",
        async (stepUp) => {
          const res = await importClusterRecovery(core, req, stepUp);
          setClusters((prev) => [...prev, res.cluster]);
          if (res.wallets[0]) {
            setSelectedId(res.wallets[0].id);
            setActiveTab("tokens");
          }
          setNotice(`${res.cluster.name} (${res.wallets.length}) restored`);
          setClusterRecoveryModal({
            open: false,
            mode: "export",
            cluster: null,
            result: null,
          });
          await loadWallets();
          ok = true;
        },
        undefined,
        undefined,
        [{ label: t("Action"), value: t("Import Cluster") }],
      );
      return ok;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not restore cluster",
      );
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleClusterFreeze(cluster: WalletCluster) {
    setBusy(true);
    setError("");
    const nextFrozen = !cluster.frozen;
    try {
      const apply = async (stepUp?: string) => {
        const res = await setWalletClusterFreeze(
          core,
          cluster.id,
          nextFrozen,
          undefined,
          stepUp,
        );
        setClusters((prev) =>
          prev.map((c) => (c.id === cluster.id ? res.cluster : c)),
        );
        setNotice(
          res.cluster.frozen ? t("Cluster frozen") : t("Cluster unfrozen"),
        );
        await loadWallets();
      };
      if (!nextFrozen) {
        await runWithStepUp(
          "unfreeze-cluster",
          "*",
          apply,
          undefined,
          undefined,
          [
            {
              label: t("Action"),
              value: `${t("Unfreeze cluster")}: ${cluster.name}`,
            },
          ],
        );
      } else {
        await apply();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not update cluster freeze",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleRunBatchDisperse(req: {
    sourceWalletId: string;
    clusterId?: string;
    targetWalletIds?: string[];
    mode: "equal" | "custom" | "smart_top_up";
    totalSol?: string;
    targetBalanceSol?: string;
    customAmountsSol?: Record<string, string>;
    dryRun: boolean;
  }): Promise<BatchDisperseResponse | null> {
    setBusy(true);
    setError("");
    try {
      if (req.dryRun) {
        return await runBatchDisperse(core, req);
      }
      let out: BatchDisperseResponse | null = null;
      await runWithStepUp(
        "execute-batch",
        "*",
        async (stepUp) => {
          out = await runBatchDisperse(core, req, stepUp);
          await refreshAllBalances();
        },
        undefined,
        undefined,
        [{ label: t("Action"), value: t("Batch disperse") }],
      );
      return out;
    } finally {
      setBusy(false);
    }
  }

  async function handleRunBatchConsolidate(req: {
    clusterId?: string;
    sourceWalletIds?: string[];
    destinationVault: string;
    keepReserveSol?: string;
    includeTokens?: boolean;
    dryRun: boolean;
  }): Promise<BatchConsolidateResponse | null> {
    setBusy(true);
    setError("");
    try {
      if (req.dryRun) {
        return await runBatchConsolidate(core, req);
      }
      let out: BatchConsolidateResponse | null = null;
      await runWithStepUp(
        "execute-batch",
        "*",
        async (stepUp) => {
          out = await runBatchConsolidate(core, req, stepUp);
          await refreshAllBalances();
        },
        undefined,
        undefined,
        [{ label: t("Action"), value: t("Consolidate to Vault") }],
      );
      return out;
    } finally {
      setBusy(false);
    }
  }

  async function handleExportTaxCsv(
    format: "standard" | "cointracker" | "koinly",
  ) {
    setError("");
    try {
      const res = await exportTaxCSV(core, format);
      const blob = new Blob([res.csv], { type: "text/csv;charset=utf-8" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = res.filename || `fased-tax-${format}.csv`;
      a.click();
      URL.revokeObjectURL(url);
      setNotice(t("Tax CSV downloaded"));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not export tax CSV");
    }
  }

  async function handlePanicEvacuate(req: {
    destinationVault: string;
    dryRun: boolean;
    reason?: string;
  }): Promise<PanicEvacuateResponse | null> {
    if (req.dryRun) {
      setBusy(true);
      setError("");
      try {
        return await runPanicEvacuate(core, req);
      } finally {
        setBusy(false);
      }
    }
    setBusy(true);
    setError("");
    let result: PanicEvacuateResponse | null = null;
    try {
      await runWithStepUp(
        "panic-evacuate",
        "*",
        async (stepUp) => {
          result = await runPanicEvacuate(core, req, stepUp);
          await loadWallets();
        },
        undefined,
        undefined,
        [
          { label: t("Action"), value: t("Evacuate to Vault") },
          { label: t("Destination"), value: req.destinationVault },
        ],
      );
      return result;
    } finally {
      setBusy(false);
    }
  }

  async function copyAddress() {
    if (!selected) return;
    try {
      await navigator.clipboard.writeText(selected.publicKey);
      setCopiedAddress(true);
      window.setTimeout(() => setCopiedAddress(false), 1400);
    } catch {
      setError(t("Copy failed"));
    }
  }

  return {
    copiedAddress,
    pendingLoosen,
    setPendingLoosen,
    handleCreateNative,
    handleAttachExternal,
    handleRestoreBackup,
    saveMiningSettings,
    activateMiningDefaults,
    savePolicy,
    saveConnections,
    activateTradingDefaults,
    handleSaveDefaultRpc,
    handleResetWalletRpc,
    handleSaveRpc,
    handleToggleFreeze,
    handleFetchRemovalPreflight,
    handleDrainWallet,
    handleArchiveWallet,
    handleUnarchiveWallet,
    handleDeleteWallet,
    handleExportBackup,
    handleRevealPrivateKey,
    handlePlanSweep,
    handlePrepareSweep,
    handleExecuteReview,
    handleCheckStatus,
    handleCreateCluster,
    handleDeriveClusterWallet,
    handleExportClusterRecovery,
    handleImportClusterRecovery,
    handleToggleClusterFreeze,
    handleRunBatchDisperse,
    handleRunBatchConsolidate,
    handleExportTaxCsv,
    handlePanicEvacuate,
    copyAddress,
  };
}
