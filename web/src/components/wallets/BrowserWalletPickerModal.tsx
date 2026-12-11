import { useCallback, useRef, useState } from "react";
import { Dialog } from "../shared";
import {
  discoverBrowserEvmProviders,
  findConnectedBrowserEvmProvider,
  type DiscoveredEvmProvider,
} from "./browser-evm-signer";

interface PickerState {
  providers: DiscoveredEvmProvider[];
  expectedAddress?: string;
}

export function useBrowserWalletPicker(t: (key: string) => string) {
  const [picker, setPicker] = useState<PickerState | null>(null);
  const resolverRef = useRef<{
    resolve: (entry: DiscoveredEvmProvider | null) => void;
    reject: (err: Error) => void;
  } | null>(null);

  const closeWithCancel = useCallback(() => {
    const pending = resolverRef.current;
    resolverRef.current = null;
    setPicker(null);
    pending?.reject(new Error("Signature cancelled in wallet"));
  }, []);

  const chooseEntry = useCallback((entry: DiscoveredEvmProvider) => {
    const pending = resolverRef.current;
    resolverRef.current = null;
    setPicker(null);
    pending?.resolve(entry);
  }, []);

  const resolveBrowserProvider = useCallback(
    async (
      expectedAddress?: string,
      knownProviders?: DiscoveredEvmProvider[],
    ): Promise<DiscoveredEvmProvider | null> => {
      const providers =
        knownProviders && knownProviders.length > 0
          ? knownProviders
          : await discoverBrowserEvmProviders();
      if (providers.length === 0) return null;
      if (providers.length === 1) return providers[0];

      // If one browser wallet already exposes expectedAddress via eth_accounts, use it directly.
      const matched = await findConnectedBrowserEvmProvider(
        providers,
        expectedAddress,
      );
      if (matched) return matched;

      // Otherwise let the owner explicitly pick MetaMask, Phantom, Rabby, etc.
      return await new Promise<DiscoveredEvmProvider | null>(
        (resolve, reject) => {
          resolverRef.current = { resolve, reject };
          setPicker({ providers, expectedAddress });
        },
      );
    },
    [],
  );

  const walletPickerModal = picker ? (
    <Dialog
      title={t("Choose Browser Wallet")}
      onClose={closeWithCancel}
      className="wt-modal-compact"
    >
      <div
        className="wt-wform"
        data-testid="browser-wallet-picker-modal"
        style={{ gap: 8 }}
      >
        {picker.expectedAddress && (
          <div className="wt-kv-row" style={{ marginBottom: 4 }}>
            <span>{t("Main Wallet")}</span>
            <span className="mono">
              {picker.expectedAddress.length > 14
                ? `${picker.expectedAddress.slice(0, 6)}…${picker.expectedAddress.slice(-4)}`
                : picker.expectedAddress}
            </span>
          </div>
        )}
        <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
          {picker.providers.map((entry) => (
            <button
              key={`${entry.rdns}-${entry.name}`}
              type="button"
              className="wt-btn-ghost"
              data-testid={`browser-wallet-option-${entry.rdns}`}
              onClick={() => chooseEntry(entry)}
              style={{
                display: "flex",
                alignItems: "center",
                justifyContent: "space-between",
                gap: 10,
                padding: "9px 12px",
                width: "100%",
                textAlign: "left",
              }}
            >
              <span style={{ display: "flex", alignItems: "center", gap: 10 }}>
                {entry.icon && (
                  <img
                    src={entry.icon}
                    alt=""
                    width={20}
                    height={20}
                    style={{ borderRadius: 4, flexShrink: 0 }}
                  />
                )}
                <strong>{entry.name}</strong>
              </span>
              <span
                className="mono"
                style={{ fontSize: 11, color: "var(--wt-text-muted)" }}
              >
                {entry.rdns}
              </span>
            </button>
          ))}
        </div>
      </div>
    </Dialog>
  ) : null;

  return {
    resolveBrowserProvider,
    walletPickerModal,
  };
}
