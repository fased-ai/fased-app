import { resolveRpcUrl, type RpcFieldState } from "./wallet-helpers";

export function SolanaRpcPicker({
  state,
  onChange,
  t,
  urlLabel = "RPC URL",
  required = true,
}: {
  state: RpcFieldState;
  onChange: (next: RpcFieldState) => void;
  t: (key: string) => string;
  urlLabel?: string;
  required?: boolean;
}) {
  return (
    <div className="wt-rpc-picker">
      <div
        className="wt-preset-chips"
        role="group"
        aria-label={t("Solana Network")}
      >
        <button
          type="button"
          aria-pressed={state.cluster === "mainnet-beta"}
          onClick={() => onChange({ ...state, cluster: "mainnet-beta" })}
        >
          {t("Mainnet")}
        </button>
        <button
          type="button"
          aria-pressed={state.cluster === "devnet"}
          onClick={() => onChange({ ...state, cluster: "devnet" })}
        >
          {t("Devnet")}
        </button>
      </div>

      <div
        className="wt-preset-chips"
        role="group"
        aria-label={t("RPC Provider")}
      >
        <button
          type="button"
          aria-pressed={state.provider === "helius"}
          onClick={() => onChange({ ...state, provider: "helius" })}
        >
          {t("Helius (Recommended)")}
        </button>
        <button
          type="button"
          aria-pressed={state.provider === "public"}
          onClick={() => onChange({ ...state, provider: "public" })}
        >
          {t("Public Solana")}
        </button>
        <button
          type="button"
          aria-pressed={state.provider === "custom"}
          onClick={() => onChange({ ...state, provider: "custom" })}
        >
          {t("Custom URL")}
        </button>
      </div>

      {state.provider === "helius" ? (
        <label className="wt-field">
          <span>{t("Helius API Key or URL")}</span>
          <input
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={state.heliusInput}
            onChange={(e) =>
              onChange({ ...state, heliusInput: e.target.value })
            }
            placeholder={
              state.cluster === "devnet"
                ? "API key or https://devnet.helius-rpc.com/?api-key=..."
                : "API key or https://mainnet.helius-rpc.com/?api-key=..."
            }
            required={required}
          />
        </label>
      ) : state.provider === "public" ? (
        <label className="wt-field">
          <span>{t(urlLabel)}</span>
          <input type="text" readOnly value={resolveRpcUrl(state)} />
        </label>
      ) : (
        <label className="wt-field">
          <span>{t(urlLabel)}</span>
          <input
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={state.customUrl}
            onChange={(e) => onChange({ ...state, customUrl: e.target.value })}
            placeholder="https://..."
            required={required}
          />
        </label>
      )}
    </div>
  );
}
