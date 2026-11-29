import {
  detectClusterFromUrl,
  networkLabel,
  resolveRpcUrl,
  type RpcClusterChoice,
  type RpcFieldState,
} from "./wallet-helpers";

export function SolanaRpcPicker({
  state,
  onChange,
  t,
  lockedCluster,
  urlLabel = "RPC URL",
}: {
  state: RpcFieldState;
  onChange: (next: RpcFieldState) => void;
  t: (key: string) => string;
  lockedCluster?: RpcClusterChoice;
  urlLabel?: string;
}) {
  const effectiveCluster = lockedCluster ?? state.cluster;
  const heliusHost =
    effectiveCluster === "devnet"
      ? "devnet.helius-rpc.com"
      : "mainnet.helius-rpc.com";

  function handleHeliusInput(val: string) {
    const detected = detectClusterFromUrl(val);
    const nextCluster = lockedCluster ?? (detected ? detected : state.cluster);
    onChange({ ...state, cluster: nextCluster, heliusInput: val });
  }

  return (
    <div className="wt-rpc-picker">
      {!lockedCluster ? (
        <div className="wt-seg" role="group" aria-label={t("Network")}>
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
      ) : (
        <div className="wt-locked-net">
          <span>{t("Network")}</span>
          <strong>{networkLabel(lockedCluster)}</strong>
        </div>
      )}

      <div
        className="wt-preset-chips"
        role="group"
        aria-label={t("RPC Provider")}
      >
        <button
          type="button"
          aria-pressed={state.provider === "helius"}
          onClick={() =>
            onChange({
              ...state,
              cluster: effectiveCluster,
              provider: "helius",
            })
          }
        >
          {t("Helius (Recommended)")}
        </button>
        <button
          type="button"
          aria-pressed={state.provider === "public"}
          onClick={() =>
            onChange({
              ...state,
              cluster: effectiveCluster,
              provider: "public",
            })
          }
        >
          {t("Public Solana")}
        </button>
        <button
          type="button"
          aria-pressed={state.provider === "custom"}
          onClick={() =>
            onChange({
              ...state,
              cluster: effectiveCluster,
              provider: "custom",
            })
          }
        >
          {t("Custom URL")}
        </button>
      </div>

      {state.provider === "helius" ? (
        <label className="wt-field">
          <span>{`${t("Helius API Key")} · ${heliusHost}`}</span>
          <input
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={state.heliusInput}
            onChange={(e) => handleHeliusInput(e.target.value)}
            placeholder={`API key or https://${heliusHost}/?api-key=...`}
            required
          />
        </label>
      ) : state.provider === "public" ? (
        <label className="wt-field">
          <span>{t(urlLabel)}</span>
          <input
            type="text"
            readOnly
            value={resolveRpcUrl({ ...state, cluster: effectiveCluster })}
          />
        </label>
      ) : (
        <label className="wt-field">
          <span>{t(urlLabel)}</span>
          <input
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={state.customUrl}
            onChange={(e) =>
              onChange({
                ...state,
                cluster: effectiveCluster,
                customUrl: e.target.value,
              })
            }
            placeholder={`https://${heliusHost}/?api-key=...`}
            required
          />
        </label>
      )}
    </div>
  );
}
