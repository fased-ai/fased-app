import { useCallback, useEffect, useRef, useState } from "react";
import { Dialog } from "../shared";
import {
  discoverBrowserEvmProviders,
  type DiscoveredEvmProvider,
} from "./browser-evm-signer";

interface PickerState {
  options: DiscoveredEvmProvider[];
  expectedAddress?: string;
}

function shortAddr(addr: string): string {
  const clean = addr.trim();
  if (clean.length <= 14) return clean;
  return `${clean.slice(0, 6)}…${clean.slice(-4)}`;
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

  useEffect(
    () => () => {
      resolverRef.current?.reject(new Error("Wallet selection closed"));
      resolverRef.current = null;
    },
    [],
  );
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
      // A permitted address does not identify the wallet the owner intends to use.
      if (resolverRef.current) throw new Error("Wallet selection in progress");
      return await new Promise<DiscoveredEvmProvider | null>(
        (resolve, reject) => {
          resolverRef.current = { resolve, reject };
          setPicker({ options: providers, expectedAddress });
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
          <>
            <div className="wt-kv-row" style={{ marginBottom: 2 }}>
              <span>{t("Main Wallet")}</span>
              <span className="mono">{shortAddr(picker.expectedAddress)}</span>
            </div>
          </>
        )}
        <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
          {picker.options.map((entry, index) => (
            <button
              key={`${entry.rdns}-${index}`}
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
                {entry.icon?.startsWith("data:image/") && (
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
