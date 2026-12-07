import { useState, type FormEvent } from "react";
import {
  Activity,
  ArrowLeftRight,
  LockKeyhole,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
} from "../../icons";
import {
  approveVenueBuilderFee,
  createVenueAccount,
  deleteVenueAccount,
  fetchVenueAccountBalance,
  testVenueAccountConnection,
  updateVenueAccountPolicy,
  type CoreRequestOnly,
  type VenueAccountPublic,
} from "../../wallets";
import { formatUsdValue, shortAddress } from "./wallet-helpers";

export function VenueAccountsPanel({
  core,
  accounts,
  t,
  onChanged,
  onOpenBridge,
}: {
  core: CoreRequestOnly;
  accounts: VenueAccountPublic[];
  t: (key: string) => string;
  onChanged: (next: VenueAccountPublic[]) => void;
  onOpenBridge: (acct?: VenueAccountPublic) => void;
}) {
  const [adding, setAdding] = useState(false);
  const [name, setName] = useState("");
  const [network, setNetwork] = useState("mainnet");
  const [mainAddress, setMainAddress] = useState("");
  const [agentAddress, setAgentAddress] = useState("");
  const [agentPrivateKey, setAgentPrivateKey] = useState("");
  const [maxOrderUsd, setMaxOrderUsd] = useState("500");
  const [maxDailyVolumeUsd, setMaxDailyVolumeUsd] = useState("2500");
  const [maxLeverage, setMaxLeverage] = useState("5");
  const [allowTasks, setAllowTasks] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const hlAccounts = accounts.filter((a) => a.venue === "hyperliquid");

  async function handleCreate(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const res = await createVenueAccount(core, {
        name: name.trim(),
        accountType: "hyperliquid_api",
        venue: "hyperliquid",
        network,
        mainAddress: mainAddress.trim(),
        agentAddress: agentAddress.trim() || undefined,
        agentPrivateKey: agentPrivateKey.trim() || undefined,
        withdrawalsEnabled: false,
        policy: {
          approvalMode: "semi_auto",
          maxOrderUsd: Number(maxOrderUsd) || 500,
          maxDailyVolumeUsd: Number(maxDailyVolumeUsd) || 2500,
          maxDailyLossUsd: Number(maxDailyVolumeUsd) || 2500,
          maxLeverage: Number(maxLeverage) || 5,
          marginMode: "isolated",
          spotOnly: false,
          allowTasks,
          allowAgents: false,
          frozen: false,
        },
      });
      onChanged([...accounts, res.account]);
      setAdding(false);
      setName("");
      setMainAddress("");
      setAgentAddress("");
      setAgentPrivateKey("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not add API wallet");
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleFreeze(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    try {
      const res = await updateVenueAccountPolicy(core, acct.id, {
        ...acct.policy,
        frozen: !acct.policy.frozen,
      });
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not update policy");
    } finally {
      setBusy(false);
    }
  }

  async function handleRefreshBalance(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await fetchVenueAccountBalance(core, acct.id);
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not refresh venue balance",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleTestConnection(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await testVenueAccountConnection(core, acct.id);
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      if (res.probe.ok) {
        setNotice(res.probe.message || "Connection verified");
      } else {
        setError(res.probe.message || "Connection test failed");
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not test venue connection",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleApproveBuilderFee(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const eth = (
        window as unknown as {
          ethereum?: {
            request: (arg: {
              method: string;
              params?: unknown[];
            }) => Promise<unknown>;
          };
        }
      ).ethereum;
      if (eth && acct.mainAddress) {
        const prep = await approveVenueBuilderFee(core, acct.id, {});
        if (prep.typedData && prep.nonce) {
          const accountsResp = (await eth.request({
            method: "eth_requestAccounts",
          })) as string[];
          const signerAddr = accountsResp?.[0] || acct.mainAddress;
          const sigHex = (await eth.request({
            method: "eth_signTypedData_v4",
            params: [signerAddr, JSON.stringify(prep.typedData)],
          })) as string;
          const clean = sigHex.replace(/^0x/i, "");
          if (clean.length !== 130) {
            throw new Error("Unexpected EIP-712 signature length from wallet");
          }
          const r = "0x" + clean.slice(0, 64);
          const s = "0x" + clean.slice(64, 128);
          let v = parseInt(clean.slice(128, 130), 16);
          if (v < 27) v += 27;
          const sub = await approveVenueBuilderFee(core, acct.id, {
            nonce: prep.nonce,
            r,
            s,
            v,
          });
          onChanged(accounts.map((a) => (a.id === acct.id ? sub.account : a)));
          if (sub.message) setNotice(sub.message);
          return;
        }
      }
      // Fallback when no injected EVM wallet is active: verify live on-chain maxBuilderFee directly from Hyperliquid L1.
      const res = await approveVenueBuilderFee(core, acct.id, {
        verifyOnchainOnly: true,
      });
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      if (res.message) setNotice(res.message);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not verify builder fee",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleDelete(id: string) {
    setBusy(true);
    setError("");
    try {
      await deleteVenueAccount(core, id);
      onChanged(accounts.filter((a) => a.id !== id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not remove account");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="wt-wpanel wt-venue-panel">
      <div className="wt-whero-top">
        <div className="wt-whero-id">
          <h2>{t("API Wallets")}</h2>
          <span className="f-pill">{hlAccounts.length}</span>
          <span className="f-pill">{t("Trade-only · No withdrawals")}</span>
        </div>
        <div className="wt-whero-actions">
          {hlAccounts.length > 0 && (
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => onOpenBridge(hlAccounts[0])}
            >
              <ArrowLeftRight size={13} aria-hidden="true" />
              <span>{t("Fund USDC")}</span>
            </button>
          )}
          <button
            type="button"
            className="wt-btn-rose-sm"
            onClick={() => setAdding((v) => !v)}
          >
            <Plus size={13} aria-hidden="true" />
            <span>{t("Hyperliquid API")}</span>
          </button>
        </div>
      </div>

      {error && <div className="wt-notice-err">{error}</div>}
      {notice && <div className="wt-notice-ok">{notice}</div>}

      {adding && (
        <form
          className="wt-wform wt-venue-form"
          onSubmit={(e) => void handleCreate(e)}
        >
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Account name")}</span>
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Hyperliquid Perps"
                required
              />
            </label>
            <label className="wt-field">
              <span>{t("Network")}</span>
              <select
                value={network}
                onChange={(e) => setNetwork(e.target.value)}
              >
                <option value="mainnet">Mainnet</option>
                <option value="testnet">Testnet</option>
              </select>
            </label>
          </div>

          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Main 0x address")}</span>
              <input
                value={mainAddress}
                onChange={(e) => setMainAddress(e.target.value)}
                placeholder="0x..."
                required
              />
            </label>
            <label className="wt-field">
              <span>{t("API / Agent 0x address")}</span>
              <input
                value={agentAddress}
                onChange={(e) => setAgentAddress(e.target.value)}
                placeholder="0x..."
              />
            </label>
          </div>
          <label className="wt-field">
            <span>{t("API / Agent private key (trade-only, encrypted)")}</span>
            <input
              type="password"
              value={agentPrivateKey}
              onChange={(e) => setAgentPrivateKey(e.target.value)}
              placeholder="0x..."
            />
          </label>

          <div className="wt-wform-row3">
            <label className="wt-field">
              <span>{t("Max order (USD)")}</span>
              <input
                type="number"
                min="1"
                value={maxOrderUsd}
                onChange={(e) => setMaxOrderUsd(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Max daily volume (USD)")}</span>
              <input
                type="number"
                min="1"
                value={maxDailyVolumeUsd}
                onChange={(e) => setMaxDailyVolumeUsd(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Max leverage")}</span>
              <input
                type="number"
                min="1"
                max="40"
                value={maxLeverage}
                onChange={(e) => setMaxLeverage(e.target.value)}
              />
            </label>
          </div>

          <label className="wt-toggle-row">
            <span>{t("Allow automated tasks")}</span>
            <input
              type="checkbox"
              checked={allowTasks}
              onChange={(e) => setAllowTasks(e.target.checked)}
            />
          </label>

          <div className="wt-wform-actions">
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => setAdding(false)}
            >
              {t("Cancel")}
            </button>
            <button type="submit" className="wt-btn-rose-sm" disabled={busy}>
              {t("Connect API wallet")}
            </button>
          </div>
        </form>
      )}

      {hlAccounts.length === 0 ? (
        <div className="wt-wempty-inline">
          {t("No Hyperliquid API wallets connected yet")}
        </div>
      ) : (
        <div className="wt-venue-list">
          {hlAccounts.map((acct) => (
            <div key={acct.id} className="wt-venue-card">
              <div className="wt-venue-card-top">
                <div className="wt-venue-title">
                  <span
                    className={`wt-dot${acct.policy.frozen ? " is-danger" : ""}`}
                    aria-hidden="true"
                  />
                  <strong>{acct.name}</strong>
                  <span className="f-pill">{acct.venue}</span>
                  {acct.network && acct.network !== "mainnet" && (
                    <span className="f-pill">{acct.network}</span>
                  )}
                  {acct.policy.frozen && (
                    <span className="f-pill is-danger">{t("Frozen")}</span>
                  )}
                  {!acct.withdrawalsEnabled && (
                    <span className="f-pill is-ok">
                      <ShieldCheck size={11} aria-hidden="true" />
                      <span>{t("Trade-only")}</span>
                    </span>
                  )}
                  {acct.brokerTagEnabled && (
                    <span
                      className="f-pill is-ok"
                      title={acct.brokerRebateNote || t("Partner routing")}
                    >
                      {t("Partner")}
                    </span>
                  )}
                  {acct.lastTestedAt ? (
                    <span
                      className={`f-pill${acct.lastConnectionOk ? " is-ok" : " is-danger"}`}
                      title={acct.lastConnectionNote || ""}
                    >
                      {acct.lastConnectionOk ? t("Connected") : t("Error")}
                    </span>
                  ) : null}
                </div>
                <div className="wt-venue-actions">
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={t("Test connection")}
                    title={t("Test connection")}
                    disabled={busy}
                    onClick={() => void handleTestConnection(acct)}
                  >
                    <Activity size={13} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={t("Refresh balance")}
                    title={t("Refresh balance")}
                    disabled={busy}
                    onClick={() => void handleRefreshBalance(acct)}
                  >
                    <RefreshCw size={13} aria-hidden="true" />
                  </button>
                  {acct.accountType === "hyperliquid_api" && (
                    <>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        onClick={() => onOpenBridge(acct)}
                      >
                        <ArrowLeftRight size={12} aria-hidden="true" />
                        <span>{t("Fund USDC")}</span>
                      </button>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy}
                        onClick={() => void handleApproveBuilderFee(acct)}
                      >
                        {acct.builderFeeApproved
                          ? `${t("Builder fee")} (${acct.builderFeeRatePct || "0.03%"}) ✓`
                          : `${t("Approve builder fee")} (${acct.builderFeeRatePct || "0.03%"})`}
                      </button>
                    </>
                  )}
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => void handleToggleFreeze(acct)}
                  >
                    <LockKeyhole size={12} aria-hidden="true" />
                    <span>
                      {acct.policy.frozen ? t("Unfreeze") : t("Freeze")}
                    </span>
                  </button>
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={t("Remove")}
                    disabled={busy}
                    onClick={() => void handleDelete(acct.id)}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                  </button>
                </div>
              </div>
              <div className="wt-venue-meta f-mono">
                {acct.balanceFetchedAt || acct.accountValueUsd ? (
                  <span>{`Equity: ${formatUsdValue(acct.accountValueUsd || 0)} (Avail: ${formatUsdValue(acct.withdrawableUsd || 0)})`}</span>
                ) : null}
                {acct.openPositions ? (
                  <span>{`${acct.openPositions} pos`}</span>
                ) : null}
                {acct.openOrders ? (
                  <span>{`${acct.openOrders} orders`}</span>
                ) : null}
                {acct.mainAddress && (
                  <span>{`Main: ${shortAddress(acct.mainAddress, 6, 4)}`}</span>
                )}
                {acct.agentAddress && (
                  <span>{`Agent: ${shortAddress(acct.agentAddress, 6, 4)}`}</span>
                )}
                {acct.maskedKey && <span>{`Key: ${acct.maskedKey}`}</span>}
                <span>{`Max $${acct.policy.maxOrderUsd}/order`}</span>
                <span>{`Volume cap $${acct.policy.maxDailyVolumeUsd || acct.policy.maxDailyLossUsd}/day`}</span>
                {acct.policy.maxLeverage ? (
                  <span>{`${acct.policy.maxLeverage}x ${acct.policy.marginMode || "isolated"}`}</span>
                ) : null}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
