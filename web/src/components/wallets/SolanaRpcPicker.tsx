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
}: {
  state: RpcFieldState;
  onChange: (next: RpcFieldState) => void;
  t: (key: string) => string;
  urlLabel?: string;
  required?: boolean;
}) {
  const currentUrl =
    state.provider === "custom" ? state.customUrl : resolveRpcUrl(state);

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
          placeholder="https://..."
          required={required}
        />
      </label>
    </div>
  );
}
