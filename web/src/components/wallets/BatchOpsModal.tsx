import { useState, type FormEvent } from "react";
import { ArrowDownLeft, ArrowUpRight, ShieldAlert, Trash2 } from "../../icons";
import { Dialog } from "../shared";
import {
  scanReclaimRent,
  type BatchConsolidateResponse,
  type BatchDisperseResponse,
  type CoreRequestOnly,
  type RentReclaimResponse,
  type SolanaWallet,
  type WalletCluster,
} from "../../wallets";
import { shortAddress } from "./wallet-helpers";

type BatchTab = "disperse" | "consolidate" | "rent" | "evacuate";

export function BatchOpsModal({
  core,
  wallets,
  clusters,
  initialTab = "disperse",
  initialClusterId = "",
  busy,
  t,
  onRunDisperse,
  onRunConsolidate,
  onExecuteReclaimRent,
  onOpenEvacuate,
  onClose,
}: {
  core: CoreRequestOnly;
  wallets: SolanaWallet[];
  clusters: WalletCluster[];
  initialTab?: BatchTab;
  initialClusterId?: string;
  busy: boolean;
  t: (key: string) => string;
  onRunDisperse: (req: {
    sourceWalletId: string;
    clusterId?: string;
    targetWalletIds?: string[];
    mode: "equal" | "custom" | "smart_top_up";
    totalSol?: string;
    targetBalanceSol?: string;
    customAmountsSol?: Record<string, string>;
    dryRun: boolean;
  }) => Promise<BatchDisperseResponse | null>;
  onRunConsolidate: (req: {
    clusterId?: string;
    sourceWalletIds?: string[];
    destinationVault: string;
    keepReserveSol?: string;
    includeTokens?: boolean;
    dryRun: boolean;
  }) => Promise<BatchConsolidateResponse | null>;
  onExecuteReclaimRent?: (req: {
    clusterId?: string;
    includeDust?: boolean;
    destinationVault?: string;
  }) => Promise<RentReclaimResponse | null>;
  onOpenEvacuate?: () => void;
  onClose: () => void;
}) {
  const nativeWallets = wallets.filter((w) => w.custody === "native_signer");
  const vaultWallets = wallets.filter(
    (w) => w.role === "vault" || w.custody === "hardware_standard",
  );
  const [tab, setTab] = useState<BatchTab>(initialTab);
  const [clusterId, setClusterId] = useState(
    initialClusterId || clusters[0]?.id || "",
  );
  const [sourceWalletId, setSourceWalletId] = useState(
    vaultWallets[0]?.id ?? nativeWallets[0]?.id ?? "",
  );
  const [disperseMode, setDisperseMode] = useState<
    "equal" | "custom" | "smart_top_up"
  >("equal");
  const [totalSol, setTotalSol] = useState("1.0");
  const [targetBalanceSol, setTargetBalanceSol] = useState("0.25");
  const [customCsv, setCustomCsv] = useState("");
  const [destinationVault, setDestinationVault] = useState(
    vaultWallets[0] ? `@wallet:${vaultWallets[0].id}` : "",
  );
  const [keepReserveSol, setKeepReserveSol] = useState("0.005");
  const [includeTokens, setIncludeTokens] = useState(false);
  const [includeDust, setIncludeDust] = useState(false);

  const [disperseRes, setDisperseRes] = useState<BatchDisperseResponse | null>(
    null,
  );
  const [consolidateRes, setConsolidateRes] =
    useState<BatchConsolidateResponse | null>(null);
  const [rentRes, setRentRes] = useState<RentReclaimResponse | null>(null);
  const [localBusy, setLocalBusy] = useState(false);
  const [error, setError] = useState("");

  function parseCustomCsv(): Record<string, string> {
    const out: Record<string, string> = {};
    for (const rawLine of customCsv.split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line || line.startsWith("#")) continue;
      const parts = line.split(/[,\s]+/).filter(Boolean);
      if (parts.length < 2) continue;
      const key = parts[0].trim();
      const amt = parts[1].trim();
      if (!key || !amt) continue;
      const matched = wallets.find(
        (w) =>
          w.id === key ||
          w.publicKey === key ||
          w.handle.toLowerCase() === key.toLowerCase() ||
          w.name.toLowerCase() === key.toLowerCase(),
      );
      out[matched ? matched.id : key] = amt;
    }
    return out;
  }

  async function handleDisperse(dryRun: boolean, e?: FormEvent) {
    e?.preventDefault();
    setError("");
    try {
      const customAmountsSol =
        disperseMode === "custom" ? parseCustomCsv() : undefined;
      if (
        disperseMode === "custom" &&
        (!customAmountsSol || Object.keys(customAmountsSol).length === 0)
      ) {
        setError(t("Enter at least one wallet,amount CSV line"));
        return;
      }
      const res = await onRunDisperse({
        sourceWalletId,
        clusterId: clusterId || undefined,
        mode: disperseMode,
        totalSol: disperseMode === "equal" ? totalSol.trim() : undefined,
        targetBalanceSol:
          disperseMode === "smart_top_up" ? targetBalanceSol.trim() : undefined,
        customAmountsSol,
        dryRun,
      });
      if (res) setDisperseRes(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Batch disperse failed");
    }
  }

  async function handleConsolidate(dryRun: boolean, e?: FormEvent) {
    e?.preventDefault();
    setError("");
    try {
      const res = await onRunConsolidate({
        clusterId: clusterId || undefined,
        destinationVault: destinationVault.trim(),
        keepReserveSol: keepReserveSol.trim(),
        includeTokens,
        dryRun,
      });
      if (res) setConsolidateRes(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Batch consolidate failed");
    }
  }

  async function handleRentScan(e: FormEvent) {
    e.preventDefault();
    setLocalBusy(true);
    setError("");
    try {
      const res = await scanReclaimRent(core, {
        clusterId: clusterId || undefined,
        includeDust,
        destinationVault: destinationVault.trim() || undefined,
      });
      setRentRes(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Rent scan failed");
    } finally {
      setLocalBusy(false);
    }
  }

  const isBusy = busy || localBusy;

  return (
    <Dialog title={t("Batch Ops & Rent Reclaim")} onClose={onClose} wide>
      <div className="wt-wmodal-stack">
        <div className="wt-tabs-underline" role="tablist">
          {(
            [
              { id: "disperse", label: t("Disperse / Top-Up") },
              { id: "consolidate", label: t("Consolidate to Vault") },
              { id: "rent", label: t("Rent Reclaim") },
              ...(onOpenEvacuate
                ? [{ id: "evacuate", label: t("Evacuate") } as const]
                : []),
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={tab === item.id}
              onClick={() => {
                setTab(item.id);
                setError("");
              }}
            >
              {item.label}
            </button>
          ))}
        </div>

        {error && <div className="wt-notice-err">{error}</div>}

        {clusters.length > 0 && tab !== "evacuate" && (
          <label className="wt-field">
            <span>{t("Target cluster")}</span>
            <select
              value={clusterId}
              onChange={(e) => {
                setClusterId(e.target.value);
                setDisperseRes(null);
                setConsolidateRes(null);
                setRentRes(null);
              }}
            >
              <option value="">{t("All native wallets")}</option>
              {clusters.map((c) => (
                <option key={c.id} value={c.id}>
                  {`${c.name} (${c.walletIds.length})`}
                </option>
              ))}
            </select>
          </label>
        )}

        {tab === "disperse" && (
          <>
            <form
              className="wt-wform"
              onSubmit={(e) => void handleDisperse(true, e)}
            >
              <div className="wt-wform-row2">
                <label className="wt-field">
                  <span>{t("Funding wallet")}</span>
                  <select
                    value={sourceWalletId}
                    onChange={(e) => setSourceWalletId(e.target.value)}
                    required
                  >
                    {nativeWallets.map((w) => (
                      <option key={w.id} value={w.id}>
                        {w.name}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="wt-field">
                  <span>{t("Mode")}</span>
                  <select
                    value={disperseMode}
                    onChange={(e) =>
                      setDisperseMode(
                        e.target.value as "equal" | "custom" | "smart_top_up",
                      )
                    }
                  >
                    <option value="equal">{t("Equal split")}</option>
                    <option value="smart_top_up">
                      {t("Smart Top-Up to target")}
                    </option>
                    <option value="custom">{t("Custom CSV amounts")}</option>
                  </select>
                </label>
              </div>
              {disperseMode === "equal" ? (
                <label className="wt-field">
                  <span>{t("Total SOL to split")}</span>
                  <input
                    value={totalSol}
                    onChange={(e) => setTotalSol(e.target.value)}
                    inputMode="decimal"
                    required
                  />
                </label>
              ) : disperseMode === "smart_top_up" ? (
                <label className="wt-field">
                  <span>{t("Target SOL balance per wallet")}</span>
                  <input
                    value={targetBalanceSol}
                    onChange={(e) => setTargetBalanceSol(e.target.value)}
                    inputMode="decimal"
                    required
                  />
                </label>
              ) : (
                <label className="wt-field">
                  <span>{t("CSV (wallet or address, SOL)")}</span>
                  <textarea
                    rows={4}
                    className="f-mono"
                    value={customCsv}
                    onChange={(e) => setCustomCsv(e.target.value)}
                    placeholder={"@wallet_1, 0.25\n@wallet_2, 0.50"}
                    required
                  />
                </label>
              )}
              <button type="submit" className="wt-btn-soft" disabled={isBusy}>
                <ArrowUpRight size={14} aria-hidden="true" />
                <span>{t("Preview disperse")}</span>
              </button>
            </form>

            {disperseRes && (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>{t("Total required")}</span>
                  <strong className="f-mono">{`${disperseRes.totalSol} SOL`}</strong>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Source balance")}</span>
                  <span className="f-mono">
                    {`${disperseRes.sourceBalanceSol} SOL`}
                  </span>
                </div>
                <div className="wt-wtable-wrap">
                  <table className="wt-wtable">
                    <thead>
                      <tr>
                        <th>{t("Wallet")}</th>
                        <th>{t("Amount")}</th>
                        <th>{t("Status")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {disperseRes.items.map((it) => (
                        <tr key={it.walletId}>
                          <td>{it.walletName}</td>
                          <td className="f-mono">{`${it.amountSol} SOL`}</td>
                          <td>
                            <span className="f-pill">{it.status}</span>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                {disperseRes.dryRun && (
                  <button
                    type="button"
                    className="wt-btn-rose"
                    disabled={isBusy || !disperseRes.sufficientBalance}
                    onClick={() => void handleDisperse(false)}
                  >
                    {disperseRes.sufficientBalance
                      ? t("Execute batch disperse")
                      : t("Insufficient source SOL")}
                  </button>
                )}
              </div>
            )}
          </>
        )}

        {tab === "consolidate" && (
          <>
            <form
              className="wt-wform"
              onSubmit={(e) => void handleConsolidate(true, e)}
            >
              <div className="wt-wform-row2">
                <label className="wt-field">
                  <span>{t("Destination vault")}</span>
                  <input
                    value={destinationVault}
                    onChange={(e) => setDestinationVault(e.target.value)}
                    placeholder="@wallet:... or Solana address"
                    required
                  />
                </label>
                <label className="wt-field">
                  <span>{t("Keep gas reserve (SOL)")}</span>
                  <input
                    value={keepReserveSol}
                    onChange={(e) => setKeepReserveSol(e.target.value)}
                    inputMode="decimal"
                  />
                </label>
              </div>
              <label className="wt-toggle-row">
                <span>{t("Also sweep SPL / Token-2022 balances")}</span>
                <input
                  type="checkbox"
                  checked={includeTokens}
                  onChange={(e) => setIncludeTokens(e.target.checked)}
                />
              </label>
              <button type="submit" className="wt-btn-soft" disabled={isBusy}>
                <ArrowDownLeft size={14} aria-hidden="true" />
                <span>{t("Preview consolidate")}</span>
              </button>
            </form>

            {consolidateRes && (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>{t("Destination")}</span>
                  <span className="f-mono">
                    {shortAddress(consolidateRes.destinationAddress, 8, 8)}
                  </span>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Total sweep")}</span>
                  <strong className="f-mono">
                    {`${consolidateRes.totalSol} SOL`}
                  </strong>
                </div>
                {consolidateRes.dryRun && (
                  <button
                    type="button"
                    className="wt-btn-rose"
                    disabled={isBusy || consolidateRes.totalLamports === "0"}
                    onClick={() => void handleConsolidate(false)}
                  >
                    {t("Consolidate to Vault")}
                  </button>
                )}
              </div>
            )}
          </>
        )}

        {tab === "rent" && (
          <>
            <form className="wt-wform" onSubmit={(e) => void handleRentScan(e)}>
              <label className="wt-toggle-row">
                <span>{t("Include spam/dust token accounts (< $0.01)")}</span>
                <input
                  type="checkbox"
                  checked={includeDust}
                  onChange={(e) => setIncludeDust(e.target.checked)}
                />
              </label>
              <button type="submit" className="wt-btn-rose" disabled={isBusy}>
                <Trash2 size={14} aria-hidden="true" />
                <span>{t("Scan empty token accounts")}</span>
              </button>
            </form>

            {rentRes && (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>{t("Wallets scanned")}</span>
                  <strong className="f-mono">{rentRes.scannedWallets}</strong>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Empty / dust accounts")}</span>
                  <strong className="f-mono">
                    {rentRes.reclaimableAccounts}
                  </strong>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Reclaimable SOL rent")}</span>
                  <strong className="f-mono">{`${rentRes.totalRentSol} SOL`}</strong>
                </div>
                {rentRes.items.length > 0 && (
                  <div className="wt-wtable-wrap">
                    <table className="wt-wtable">
                      <thead>
                        <tr>
                          <th>{t("Wallet")}</th>
                          <th>{t("Token")}</th>
                          <th>{t("Rent")}</th>
                          <th>{t("Status")}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {rentRes.items.map((it) => (
                          <tr key={`${it.walletId}:${it.mint}`}>
                            <td>{it.walletName}</td>
                            <td className="f-mono">{it.symbol}</td>
                            <td className="f-mono">{`${it.rentSol} SOL`}</td>
                            <td>
                              <span
                                className={`f-pill${it.status === "executed" ? " is-ok" : it.status === "failed" ? " is-danger" : ""}`}
                              >
                                {it.status || "planned"}
                              </span>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
                {!rentRes.executed &&
                  rentRes.items.length > 0 &&
                  onExecuteReclaimRent && (
                    <button
                      type="button"
                      className="wt-btn-rose"
                      disabled={isBusy}
                      onClick={async () => {
                        setError("");
                        try {
                          const res = await onExecuteReclaimRent({
                            clusterId: clusterId || undefined,
                            includeDust,
                            destinationVault:
                              destinationVault.trim() || undefined,
                          });
                          if (res) setRentRes(res);
                        } catch (err) {
                          setError(
                            err instanceof Error
                              ? err.message
                              : "Rent reclaim execution failed",
                          );
                        }
                      }}
                    >
                      {rentRes.items.some((i) => i.kind === "dust_token")
                        ? t("Burn dust & reclaim SOL rent")
                        : t("Close empty accounts & reclaim SOL")}
                    </button>
                  )}
              </div>
            )}
          </>
        )}

        {tab === "evacuate" && onOpenEvacuate && (
          <div className="wt-form-stack">
            <span className="wt-wmeta-note">
              {t(
                "Freeze active non-vault wallets and sweep all available SOL & SPL balances into a designated Vault wallet.",
              )}
            </span>
            <button
              type="button"
              className="wt-btn-rose"
              disabled={isBusy}
              onClick={() => {
                onClose();
                onOpenEvacuate();
              }}
            >
              <ShieldAlert size={14} aria-hidden="true" />
              <span>{t("Evacuate to Vault")}</span>
            </button>
          </div>
        )}
      </div>
    </Dialog>
  );
}
