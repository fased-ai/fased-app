import { ExternalLink } from "../../icons";
import {
  detectClusterFromUrl,
  resolveRpcUrl,
  type RpcFieldState,
} from "./wallet-helpers";

export function SolanaRpcPicker({
  state,
  onChange,
  t,
  urlLabel = "RPC URL",
  required = true,
  allowPublicToggle = true,
}: {
  state: RpcFieldState;
  onChange: (next: RpcFieldState) => void;
  t: (key: string) => string;
  urlLabel?: string;
  required?: boolean;
  allowPublicToggle?: boolean;
}) {
  const isPublic = state.provider === "public";
  const currentUrl =
    state.provider === "custom"
      ? state.customUrl
      : isPublic
        ? ""
        : resolveRpcUrl(state);

  return (
    <div className="wt-rpc-picker">
      <label className="wt-field">
        <span>{t(urlLabel)}</span>
        <input
          type="password"
          autoComplete="off"
          spellCheck={false}
          value={currentUrl}
          onChange={(e) => {
            const url = e.target.value;
            const detected = detectClusterFromUrl(url);
            onChange({
              cluster: detected ?? state.cluster,
              provider: "custom",
              heliusInput: "",
              customUrl: url,
            });
          }}
          placeholder={
            isPublic
              ? `${t("Public RPC")} (${state.cluster === "devnet" ? "devnet" : "mainnet"})`
              : "https://..."
          }
          required={required && !isPublic}
        />
      </label>
      <div className="wt-rpc-picker-foot">
        {allowPublicToggle && (
          <button
            type="button"
            className={`wt-btn-soft${isPublic ? " is-active" : ""}`}
            aria-pressed={isPublic}
            onClick={() =>
              onChange({
                cluster: state.cluster,
                provider: isPublic ? "custom" : "public",
                heliusInput: "",
                customUrl: "",
              })
            }
          >
            {isPublic ? t("Public RPC active") : t("Use Public RPC")}
          </button>
        )}
        <a
          className="wt-rpc-rec-link"
          href="https://www.helius.dev/"
          target="_blank"
          rel="noopener noreferrer"
        >
          <span>{t("Recommended: Helius")}</span>
          <ExternalLink size={11} aria-hidden="true" />
        </a>
      </div>
      {isPublic && (
        <div className="wt-notice-warn" role="status">
          {t(
            "Public RPC is rate-limited. Add a private RPC for reliable mining & swaps.",
          )}
        </div>
      )}
    </div>
  );
}
