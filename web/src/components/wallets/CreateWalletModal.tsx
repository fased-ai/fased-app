import { useState, type FormEvent } from "react";
import {
  Bot,
  Check,
  Eye,
  LockKeyhole,
  Pickaxe,
  Shield,
  TrendingUp,
} from "../../icons";
import { Dialog } from "../shared";
import {
  connectWalletStandardAccount,
  discoverSolanaWalletProviders,
} from "../../wallet-standard";
import type { SolanaWallet, WalletRole, WalletRPCStatus } from "../../wallets";
import { SolanaRpcPicker } from "./SolanaRpcPicker";
import {
  clearRpcSecrets,
  defaultRpcState,
  resolveRpcUrl,
  rolePlaceholderName,
  rpcProviderLabel,
  shortAddress,
  type RpcFieldState,
} from "./wallet-helpers";

export type CreateModalTab = "create" | "hardware" | "watch" | "restore";

const PURPOSE_CAPABILITY_SUMMARY: Record<string, string> = {
  mining: "WEN Mining · Auto-reveal, auto-claim & optional Vault sweep",
  trading: "Solana swaps · Any SPL / Token-2022 token, triggers & bots",
  agent: "AI & Tasks · Autonomous task execution under spend caps",
  vault: "Cold storage · Manual approval only & auto-sweep target",
};

const PURPOSE_CARDS: readonly {
  id: WalletRole;
  label: string;
  icon: typeof Pickaxe;
}[] = [
  { id: "mining", label: "WEN Mining", icon: Pickaxe },
  { id: "trading", label: "Trading", icon: TrendingUp },
  { id: "agent", label: "AI & Bots", icon: Bot },
  { id: "vault", label: "Vault", icon: LockKeyhole },
];

export function CreateWalletModal({
  initialTab = "create",
  initialRole = "mining",
  defaultRpc = null,
  createdWallet = null,
  busy,
  t,
  onClose,
  onCreateNative,
  onAttachExternal,
  onRestoreBackup,
  onActivateMining,
  onActivateTrading,
  onDetectedProvider,
}: {
  initialTab?: CreateModalTab;
  initialRole?: WalletRole;
  defaultRpc?: WalletRPCStatus | null;
  createdWallet?: SolanaWallet | null;
  busy: boolean;
  t: (key: string) => string;
  onClose: () => void;
  onCreateNative: (req: {
    name: string;
    role: WalletRole;
    rpcUrl: string;
  }) => Promise<SolanaWallet | null>;
  onAttachExternal: (req: {
    custody: "hardware_standard" | "watch_only";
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
  onActivateMining: (wallet: SolanaWallet) => Promise<void>;
  onActivateTrading: (wallet: SolanaWallet) => Promise<void>;
  onDetectedProvider: (providerName: string) => void;
}) {
  const [tab, setTab] = useState<CreateModalTab>(initialTab);
  const [localError, setLocalError] = useState("");
  const hasGlobalRpc = Boolean(defaultRpc?.configured);

  // Create New state
  const [role, setRole] = useState<WalletRole>(
    initialRole === "watch" ? "mining" : initialRole,
  );
  const [name, setName] = useState("");
  const [useCustomCreateRpc, setUseCustomCreateRpc] = useState(!hasGlobalRpc);
  const [rpcState, setRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState("mainnet-beta", "helius"),
  );

  // Hardware / Watch state
  const [extName, setExtName] = useState("");
  const [extPubKey, setExtPubKey] = useState("");
  const [useCustomExtRpc, setUseCustomExtRpc] = useState(!hasGlobalRpc);
  const [extRpcState, setExtRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState("mainnet-beta", "helius"),
  );
  const [detectedName, setDetectedName] = useState("");

  // Restore state
  const [restoreArchiveText, setRestoreArchiveText] = useState("");
  const [restoreName, setRestoreName] = useState("");
  const [restorePassphrase, setRestorePassphrase] = useState("");
  const [useCustomRestoreRpc, setUseCustomRestoreRpc] = useState(!hasGlobalRpc);
  const [restoreRpcState, setRestoreRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState("mainnet-beta", "helius"),
  );

  function handleClose() {
    setRpcState((p) => clearRpcSecrets(p));
    setExtRpcState((p) => clearRpcSecrets(p));
    setRestoreRpcState((p) => clearRpcSecrets(p));
    setRestorePassphrase("");
    setRestoreArchiveText("");
    onClose();
  }

  async function handleCreateSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const needCustom = useCustomCreateRpc || !hasGlobalRpc;
    const rpcUrl = needCustom ? resolveRpcUrl(rpcState) : "";
    if (needCustom && !rpcUrl) {
      setLocalError(t("Enter a Helius API key or Solana RPC URL"));
      return;
    }
    await onCreateNative({
      name: name.trim() || rolePlaceholderName(role),
      role,
      rpcUrl,
    });
    setRpcState((p) => clearRpcSecrets(p));
  }

  async function handleDetectHardware() {
    setLocalError("");
    try {
      const available = discoverSolanaWalletProviders();
      const { provider, account } = await connectWalletStandardAccount(
        available[0]?.name,
      );
      setDetectedName(provider.name);
      onDetectedProvider(provider.name);
      setExtPubKey(account.address);
      if (!extName.trim()) setExtName(`${provider.name} Vault`);
    } catch (err) {
      setLocalError(
        err instanceof Error
          ? err.message
          : t("Could not detect a browser wallet"),
      );
    }
  }

  async function handleAttachSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const needCustom = useCustomExtRpc || !hasGlobalRpc;
    const rpcUrl = needCustom ? resolveRpcUrl(extRpcState) : "";
    if (needCustom && !rpcUrl) {
      setLocalError(t("Enter a Helius API key or Solana RPC URL"));
      return;
    }
    const isWatch = tab === "watch";
    const attached = await onAttachExternal({
      custody: isWatch ? "watch_only" : "hardware_standard",
      name: extName.trim() || (isWatch ? "Watch Wallet" : "Hardware Vault"),
      role: isWatch ? "watch" : "vault",
      publicKey: extPubKey.trim(),
      rpcUrl,
    });
    if (attached) {
      handleClose();
    }
  }

  async function handleRestoreSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const needCustom = useCustomRestoreRpc || !hasGlobalRpc;
    const rpcUrl = needCustom ? resolveRpcUrl(restoreRpcState) : "";
    if (needCustom && !rpcUrl) {
      setLocalError(t("Enter a Helius API key or Solana RPC URL"));
      return;
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(restoreArchiveText);
    } catch {
      setLocalError(t("Invalid backup file"));
      return;
    }
    await onRestoreBackup({
      archive: parsed,
      passphrase: restorePassphrase,
      name: restoreName.trim(),
      rpcUrl,
    });
  }

  function renderRpcSection(
    useCustom: boolean,
    setUseCustom: (v: boolean) => void,
    state: RpcFieldState,
    setState: (next: RpcFieldState) => void,
  ) {
    if (!hasGlobalRpc) {
      return <SolanaRpcPicker state={state} onChange={setState} t={t} />;
    }
    return (
      <div className="wt-rpc-inherit-box">
        <div className="wt-rpc-inherit-row">
          <div>
            <span className="wt-wmeta-note">{t("Solana RPC")}</span>
            <strong>{`${t("Uses workspace RPC")} (${rpcProviderLabel(defaultRpc?.host)})`}</strong>
          </div>
          <button
            type="button"
            className="wt-btn-soft"
            onClick={() => setUseCustom(!useCustom)}
          >
            {useCustom
              ? t("Use Workspace RPC")
              : t("Use dedicated RPC for this wallet")}
          </button>
        </div>
        {useCustom && (
          <SolanaRpcPicker state={state} onChange={setState} t={t} />
        )}
      </div>
    );
  }

  if (createdWallet) {
    const isMining = createdWallet.role === "mining";
    return (
      <Dialog title={t("Wallet Created")} onClose={handleClose}>
        <div className="wt-form-stack">
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Wallet")}</span>
              <strong>{createdWallet.name}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Address")}</span>
              <code className="f-mono">
                {shortAddress(createdWallet.publicKey, 8, 8)}
              </code>
            </div>
            <div className="wt-review-kv">
              <span>{t("RPC endpoint")}</span>
              <code className="f-mono">
                {createdWallet.rpc.host ||
                  rpcProviderLabel(createdWallet.rpc.host)}
              </code>
            </div>
          </div>

          <div className="wt-wcreated-next">
            <strong>
              {isMining
                ? t("Ready for WEN Mining?")
                : t("Ready for Trading & Swaps?")}
            </strong>
            <span className="wt-wmeta-note">
              {isMining
                ? "0.5 SOL / round · 5 SOL / day · Auto with limits"
                : "1 SOL / trade · 5 SOL / day · Auto with limits"}
            </span>
          </div>

          <div className="wt-rail-btns">
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={handleClose}
            >
              {t("Later")}
            </button>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy}
              onClick={async () => {
                if (isMining) {
                  await onActivateMining(createdWallet);
                } else {
                  await onActivateTrading(createdWallet);
                }
              }}
            >
              <Check size={14} aria-hidden="true" />
              <span>
                {isMining ? t("Activate for Mining") : t("Enable Trading")}
              </span>
            </button>
          </div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog title={t("Add Wallet")} onClose={handleClose}>
      <div className="wt-form-stack">
        <div className="wt-tabs-underline" role="tablist">
          {(
            [
              { id: "create", label: "Create New" },
              { id: "hardware", label: "Hardware" },
              { id: "watch", label: "Watch" },
              { id: "restore", label: "Restore" },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={tab === item.id}
              onClick={() => {
                setTab(item.id);
                setLocalError("");
              }}
            >
              {t(item.label)}
            </button>
          ))}
        </div>

        {localError && <div className="wt-notice-err">{localError}</div>}

        {tab === "create" ? (
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleCreateSubmit(e)}
          >
            <div className="wt-field">
              <span>{t("Purpose")}</span>
              <div
                className="wt-purpose-grid"
                role="group"
                aria-label={t("Purpose")}
              >
                {PURPOSE_CARDS.map((card) => {
                  const Icon = card.icon;
                  const active = role === card.id;
                  return (
                    <button
                      key={card.id}
                      type="button"
                      className="wt-purpose-card"
                      aria-pressed={active}
                      onClick={() => setRole(card.id)}
                    >
                      <Icon size={15} aria-hidden="true" />
                      <span>{t(card.label)}</span>
                    </button>
                  );
                })}
              </div>
              {PURPOSE_CAPABILITY_SUMMARY[role] && (
                <span className="wt-wmeta-note">
                  {t(PURPOSE_CAPABILITY_SUMMARY[role])}
                </span>
              )}
            </div>

            <label className="wt-field">
              <span>{t("Wallet name")}</span>
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={rolePlaceholderName(role)}
              />
            </label>

            {renderRpcSection(
              useCustomCreateRpc,
              setUseCustomCreateRpc,
              rpcState,
              setRpcState,
            )}

            <button type="submit" className="wt-btn-rose" disabled={busy}>
              <Shield size={15} aria-hidden="true" />
              <span>{t("Create Wallet")}</span>
            </button>
          </form>
        ) : tab === "hardware" || tab === "watch" ? (
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleAttachSubmit(e)}
          >
            {tab === "hardware" && (
              <div className="wt-wdetect-row">
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() => void handleDetectHardware()}
                >
                  {t("Detect browser wallet")}
                </button>
                {detectedName && (
                  <span className="f-pill is-ok">{detectedName}</span>
                )}
              </div>
            )}

            <label className="wt-field">
              <span>{t("Wallet name")}</span>
              <input
                value={extName}
                onChange={(e) => setExtName(e.target.value)}
                placeholder={tab === "watch" ? "Watch Wallet" : "Ledger Vault"}
              />
            </label>

            <label className="wt-field">
              <span>{t("Solana Address")}</span>
              <input
                value={extPubKey}
                onChange={(e) => setExtPubKey(e.target.value)}
                placeholder={t("Paste Solana address")}
                spellCheck={false}
                required
              />
            </label>

            {renderRpcSection(
              useCustomExtRpc,
              setUseCustomExtRpc,
              extRpcState,
              setExtRpcState,
            )}

            <button type="submit" className="wt-btn-rose" disabled={busy}>
              {tab === "watch" ? (
                <Eye size={15} aria-hidden="true" />
              ) : (
                <LockKeyhole size={15} aria-hidden="true" />
              )}
              <span>
                {tab === "watch"
                  ? t("Add Watch Wallet")
                  : t("Connect Hardware Wallet")}
              </span>
            </button>
          </form>
        ) : (
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleRestoreSubmit(e)}
          >
            <label className="wt-field">
              <span>{t("Encrypted backup file")}</span>
              <input
                type="file"
                accept=".json,application/json"
                onChange={async (e) => {
                  const file = e.target.files?.[0];
                  if (!file) return;
                  setRestoreArchiveText(await file.text());
                }}
              />
            </label>

            <label className="wt-field">
              <span>{t("Wallet name")}</span>
              <input
                value={restoreName}
                onChange={(e) => setRestoreName(e.target.value)}
                placeholder={t("Restored Wallet")}
              />
            </label>

            {renderRpcSection(
              useCustomRestoreRpc,
              setUseCustomRestoreRpc,
              restoreRpcState,
              setRestoreRpcState,
            )}

            <label className="wt-field">
              <span>{t("Backup passphrase")}</span>
              <input
                type="password"
                minLength={12}
                autoComplete="current-password"
                value={restorePassphrase}
                onChange={(e) => setRestorePassphrase(e.target.value)}
                required
              />
            </label>

            <button
              type="submit"
              className="wt-btn-rose"
              disabled={busy || !restoreArchiveText}
            >
              <span>{t("Restore wallet")}</span>
            </button>
          </form>
        )}
      </div>
    </Dialog>
  );
}
