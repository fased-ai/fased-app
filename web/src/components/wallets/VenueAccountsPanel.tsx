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

const CEX_VENUES = [
  { id: "binance", label: "Binance" },
  { id: "kraken", label: "Kraken" },
  { id: "coinbase", label: "Coinbase" },
  { id: "okx", label: "OKX" },
  { id: "bybit", label: "Bybit" },
  { id: "lighter", label: "Lighter" },
  { id: "polymarket", label: "Polymarket" },
];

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
  const [addingKind, setAddingKind] = useState<
    "" | "hyperliquid_api" | "cex_api"
  >("");
  const [name, setName] = useState("");
  const [venue, setVenue] = useState("binance");
  const [network, setNetwork] = useState("mainnet");
  const [mainAddress, setMainAddress] = useState("");
  const [agentAddress, setAgentAddress] = useState("");
  const [agentPrivateKey, setAgentPrivateKey] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [apiSecret, setApiSecret] = useState("");
  const [passphrase, setPassphrase] = useState("");
  const [withdrawalsEnabled, setWithdrawalsEnabled] = useState(false);
  const [maxOrderUsd, setMaxOrderUsd] = useState("500");
  const [maxDailyLossUsd, setMaxDailyLossUsd] = useState("250");
  const [maxLeverage, setMaxLeverage] = useState("5");
  const [allowTasks, setAllowTasks] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  async function handleCreate(e: FormEvent) {
    e.preventDefault();
    if (!addingKind) return;
    setBusy(true);
    setError("");
    try {
      const isHL = addingKind === "hyperliquid_api";
      const res = await createVenueAccount(core, {
        name: name.trim(),
        accountType: addingKind,
        venue: isHL ? "hyperliquid" : venue,
        network,
        mainAddress: isHL ? mainAddress.trim() : undefined,
        agentAddress: isHL ? agentAddress.trim() : undefined,
        agentPrivateKey: isHL ? agentPrivateKey.trim() : undefined,
        apiKey: !isHL ? apiKey.trim() : undefined,
        apiSecret: !isHL ? apiSecret.trim() : undefined,
        passphrase: !isHL && passphrase.trim() ? passphrase.trim() : undefined,
        withdrawalsEnabled: !isHL && withdrawalsEnabled,
        policy: {
          approvalMode: withdrawalsEnabled ? "manual_review" : "semi_auto",
          maxOrderUsd: Number(maxOrderUsd) || 500,
          maxDailyVolumeUsd: (Number(maxOrderUsd) || 500) * 5,
          maxDailyLossUsd: Number(maxDailyLossUsd) || 250,
          maxLeverage: isHL ? Number(maxLeverage) || 5 : undefined,
          marginMode: "isolated",
          spotOnly: !isHL,
          allowTasks: !withdrawalsEnabled && allowTasks,
          allowAgents: false,
          frozen: false,
        },
      });
      onChanged([...accounts, res.account]);
      setAddingKind("");
      setName("");
      setMainAddress("");
      setAgentAddress("");
      setAgentPrivateKey("");
      setApiKey("");
      setApiSecret("");
      setPassphrase("");
      setWithdrawalsEnabled(false);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not add exchange account",
      );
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
        <div className="wt-whero-title">
          <h2>{t("Hyperliquid & Exchanges")}</h2>
          <span className="f-pill">{accounts.length}</span>
        </div>
        <div className="wt-whero-actions">
          <button
            type="button"
            className="wt-btn-soft"
            onClick={() =>
              onOpenBridge(accounts.find((a) => a.venue === "hyperliquid"))
            }
          >
            <ArrowLeftRight size={13} aria-hidden="true" />
            <span>{t("Bridge to Hyperliquid")}</span>
          </button>
          <button
            type="button"
            className="wt-btn-soft"
            onClick={() =>
              setAddingKind((k) =>
                k === "hyperliquid_api" ? "" : "hyperliquid_api",
              )
            }
          >
            <Plus size={13} aria-hidden="true" />
            <span>{t("Hyperliquid API")}</span>
          </button>
          <button
            type="button"
            className="wt-btn-rose-sm"
            onClick={() =>
              setAddingKind((k) => (k === "cex_api" ? "" : "cex_api"))
            }
          >
            <Plus size={13} aria-hidden="true" />
            <span>{t("Exchange API")}</span>
          </button>
        </div>
      </div>

      {error && <div className="wt-notice-err">{error}</div>}
      {notice && <div className="wt-notice-ok">{notice}</div>}

      {addingKind && (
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
                placeholder={
                  addingKind === "hyperliquid_api"
                    ? "Hyperliquid Perps"
                    : "Binance Spot"
                }
                required
              />
            </label>
            {addingKind === "cex_api" ? (
              <div className="wt-wform-row2">
                <label className="wt-field">
                  <span>{t("Exchange")}</span>
                  <select
                    value={venue}
                    onChange={(e) => setVenue(e.target.value)}
                  >
                    {CEX_VENUES.map((v) => (
                      <option key={v.id} value={v.id}>
                        {v.label}
                      </option>
                    ))}
                  </select>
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
            ) : (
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
            )}
          </div>

          {addingKind === "hyperliquid_api" ? (
            <>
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
                <span>
                  {t("API / Agent private key (trade-only, encrypted)")}
                </span>
                <input
                  type="password"
                  value={agentPrivateKey}
                  onChange={(e) => setAgentPrivateKey(e.target.value)}
                  placeholder="0x..."
                />
              </label>
            </>
          ) : (
            <>
              <div className="wt-wform-row2">
                <label className="wt-field">
                  <span>{t("API key")}</span>
                  <input
                    value={apiKey}
                    onChange={(e) => setApiKey(e.target.value)}
                    required
                  />
                </label>
                <label className="wt-field">
                  <span>{t("API secret")}</span>
                  <input
                    type="password"
                    value={apiSecret}
                    onChange={(e) => setApiSecret(e.target.value)}
                    required
                  />
                </label>
              </div>
              {(venue === "okx" || venue === "coinbase") && (
                <label className="wt-field">
                  <span>
                    {venue === "okx"
                      ? t("API passphrase")
                      : t("API passphrase (optional)")}
                  </span>
                  <input
                    type="password"
                    value={passphrase}
                    onChange={(e) => setPassphrase(e.target.value)}
                    required={venue === "okx"}
                  />
                </label>
              )}
              <label className="wt-toggle-row">
                <span>{t("API key has withdrawals enabled")}</span>
                <input
                  type="checkbox"
                  checked={withdrawalsEnabled}
                  onChange={(e) => setWithdrawalsEnabled(e.target.checked)}
                />
              </label>
            </>
          )}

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
              <span>{t("Max daily loss (USD)")}</span>
              <input
                type="number"
                min="1"
                value={maxDailyLossUsd}
                onChange={(e) => setMaxDailyLossUsd(e.target.value)}
              />
            </label>
            {addingKind === "hyperliquid_api" && (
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
            )}
          </div>

          <label className="wt-toggle-row">
            <span>{t("Allow automated tasks")}</span>
            <input
              type="checkbox"
              disabled={withdrawalsEnabled}
              checked={!withdrawalsEnabled && allowTasks}
              onChange={(e) => setAllowTasks(e.target.checked)}
            />
          </label>

          <div className="wt-wform-actions">
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => setAddingKind("")}
            >
              {t("Cancel")}
            </button>
            <button type="submit" className="wt-btn-rose-sm" disabled={busy}>
              {t("Connect account")}
            </button>
          </div>
        </form>
      )}

      {accounts.length === 0 ? (
        <div className="wt-wempty-inline">
          {t("No Hyperliquid or exchange accounts connected yet")}
        </div>
      ) : (
        <div className="wt-venue-list">
          {accounts.map((acct) => (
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
                <span>{`Loss cap $${acct.policy.maxDailyLossUsd}/day`}</span>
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
