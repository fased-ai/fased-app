import { useCallback, useRef, useState } from "react";
import { Dialog } from "../shared";
import {
  discoverBrowserEvmProviders,
  probeBrowserEvmProviders,
  type DiscoveredEvmProvider,
} from "./browser-evm-signer";

interface ProbedPickerOption {
  entry: DiscoveredEvmProvider;
  accounts: string[];
}

interface PickerState {
  options: ProbedPickerOption[];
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

      // Probe both eth_accounts and wallet_getPermissions so multi-account wallets
      // that already permitted expectedAddress auto-match without popping.
      const probed = await probeBrowserEvmProviders(providers);
      const want = (expectedAddress || "").trim().toLowerCase();
      if (want) {
        const matched = probed.find((item) =>
          item.accounts.some((addr) => addr.trim().toLowerCase() === want),
        );
        if (matched) return matched.entry;
      }

      // Otherwise let the owner explicitly pick MetaMask, Phantom, Rabby, etc.
      return await new Promise<DiscoveredEvmProvider | null>(
        (resolve, reject) => {
          resolverRef.current = { resolve, reject };
          setPicker({ options: probed, expectedAddress });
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
            <p
              className="subtle"
              style={{ fontSize: 11.5, margin: "0 0 4px", lineHeight: 1.45 }}
            >
              {t(
                "Pick the wallet holding this address. In MetaMask, you can check multiple accounts when prompted so Hyperliquid and Lighter both sign without switching.",
              )}
            </p>
          </>
        )}
        <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
          {picker.options.map(({ entry, accounts }) => (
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
                {accounts.length > 0
                  ? shortAddr(accounts[0])
                  : t("Not connected")}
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
