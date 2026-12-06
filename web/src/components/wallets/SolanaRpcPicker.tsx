import { useRef } from "react";
import {
  detectClusterFromUrl,
  networkShortLabel,
  resolveRpcUrl,
  type RpcFieldState,
} from "./wallet-helpers";

const QUICK_RPC_TEMPLATES: readonly { label: string; url: string }[] = [
  { label: "Helius Devnet", url: "https://devnet.helius-rpc.com/?api-key=" },
  {
    label: "Helius Mainnet",
    url: "https://mainnet.helius-rpc.com/?api-key=",
  },
  { label: "Public Devnet", url: "https://api.devnet.solana.com" },
  { label: "Public Mainnet", url: "https://api.mainnet-beta.solana.com" },
];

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
  const inputRef = useRef<HTMLInputElement>(null);
  const currentUrl =
    state.provider === "custom" ? state.customUrl : resolveRpcUrl(state);
  const detectedCluster = detectClusterFromUrl(currentUrl);

  return (
    <div className="wt-rpc-picker">
      <div
        className="wt-preset-chips"
        role="group"
        aria-label={t("Quick RPC presets")}
      >
        {QUICK_RPC_TEMPLATES.map((tpl) => (
          <button
            key={tpl.label}
            type="button"
            aria-pressed={currentUrl === tpl.url}
            onClick={() => {
              const detected = detectClusterFromUrl(tpl.url);
              onChange({
                cluster: detected ?? state.cluster,
                provider: "custom",
                heliusInput: "",
                customUrl: tpl.url,
              });
              inputRef.current?.focus();
            }}
          >
            {t(tpl.label)}
          </button>
        ))}
      </div>

      <label className="wt-field">
        <span>{t(urlLabel)}</span>
        <input
          ref={inputRef}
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
          placeholder="https://devnet.helius-rpc.com/?api-key=... or https://..."
          required={required}
        />
      </label>

      <div className="wt-wdetect-row">
        <span className={`f-pill${detectedCluster ? " is-ok" : ""}`}>
          {detectedCluster
            ? `${t("Auto-detected")}: ${networkShortLabel(detectedCluster)}`
            : t("Network auto-detected from endpoint")}
        </span>
      </div>
    </div>
  );
}
