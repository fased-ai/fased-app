import { useEffect, useState, type FormEvent } from "react";
import { ExternalLink, KeyRound, Shield } from "../../icons";
import {
  fetchPrivateSendConfig,
  savePrivateSendConfig,
  type CoreRequestOnly,
  type PrivateSendConfig,
} from "../../wallets";
import { ServiceQuotasSection } from "../ServiceQuotasSection";
import { Dialog } from "../shared";

export function ApiUsageModal({
  core,
  t,
  onClose,
}: {
  core: CoreRequestOnly;
  t: (key: string) => string;
  onClose: () => void;
}) {
  const [rkCfg, setRkCfg] = useState<PrivateSendConfig | null>(null);
  const [apiKeyInput, setApiKeyInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    void fetchPrivateSendConfig(core)
      .then((res) => {
        if (!cancelled) setRkCfg(res);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [core]);

  async function handleSaveKey(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await savePrivateSendConfig(core, apiKeyInput.trim());
      setRkCfg(res);
      setApiKeyInput("");
      setNotice(
        res.hasApiKey
          ? t("RocketX API key saved")
          : t("RocketX API key cleared"),
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not save RocketX key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleClearKey() {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await savePrivateSendConfig(core, "");
      setRkCfg(res);
      setApiKeyInput("");
      setNotice(t("RocketX API key cleared"));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not clear RocketX key"),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog title={t("API & Usage")} onClose={onClose}>
      <div className="wt-form-stack">
        {error && <div className="wt-notice-err">{error}</div>}
        {notice && <div className="wt-notice-ok">{notice}</div>}

        <div className="wt-wcard">
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <KeyRound size={14} aria-hidden="true" />
              <h3>{t("RocketX PAL (Private Send)")}</h3>
            </div>
            <span
              className={`f-pill${rkCfg?.hasApiKey ? " is-ok" : ""}`}
              data-tooltip={
                rkCfg?.hasApiKey
                  ? `${t("Source")}: ${rkCfg.source}`
                  : t("Estimated routes only until a key is set")
              }
              data-tooltip-align="right"
            >
              {rkCfg?.hasApiKey
                ? rkCfg.source === "partner"
                  ? t("Partner")
                  : rkCfg.maskedApiKey || t("Configured")
                : t("Not set")}
            </span>
          </div>

          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleSaveKey(e)}
          >
            <div className="wt-pal-key-row">
              <input
                type="password"
                aria-label={t("RocketX API key")}
                placeholder={t("Paste RocketX x-api-key…")}
                value={apiKeyInput}
                onChange={(e) => setApiKeyInput(e.target.value)}
              />
              <button
                type="submit"
                className="wt-btn-rose-sm"
                disabled={busy || !apiKeyInput.trim()}
              >
                {t("Save")}
              </button>
              {rkCfg?.hasApiKey && rkCfg.source === "user" && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() => void handleClearKey()}
                >
                  {t("Clear")}
                </button>
              )}
            </div>
            <div className="wt-wcard-head">
              <span className="wt-field-hint">
                {t("Encrypted locally for live Private Send deposit quotes.")}
              </span>
              <a
                className="wt-rpc-rec-link"
                href="https://rocketx.exchange/apis"
                target="_blank"
                rel="noopener noreferrer"
              >
                <span>{t("Get key")}</span>
                <ExternalLink size={11} aria-hidden="true" />
              </a>
            </div>
          </form>
        </div>

        <div className="wt-wcard">
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <Shield size={14} aria-hidden="true" />
              <h3>{t("RPC & Routing Quotas")}</h3>
            </div>
          </div>
          <ServiceQuotasSection
            core={core}
            category="data_api"
            serviceIds={["helius", "evm_rpc", "jupiter", "rocketx"]}
            compact
            t={t}
          />
        </div>
      </div>
    </Dialog>
  );
}
