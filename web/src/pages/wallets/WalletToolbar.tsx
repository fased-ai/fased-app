import type { WalletSession } from "./useWalletSession";
import type { WalletControls } from "./useWalletControls";
import {
  BookOpen,
  ChevronDown,
  Download,
  Globe2,
  Layers,
  LockKeyhole,
} from "../../icons";
import { formatUsdValue } from "../../components/wallets/wallet-helpers";
export function WalletToolbar({
  session,
  controls,
}: {
  session: WalletSession;
  controls: WalletControls;
}) {
  return (
    <>
      <header
        className="wt-subbar wt-wallets-subbar"
        role="region"
        aria-label={session.t("Wallets")}
      >
        <div className="wt-subbar-left">
          <div
            className="wt-subbar-nav"
            role="tablist"
            aria-label={session.t("Wallet sections")}
          >
            {(
              [
                {
                  id: "solana",
                  label: session.t("Solana"),
                  count: session.wallets.length,
                },
                {
                  id: "evm",
                  label: session.t("EVM"),
                  count: session.evmWallets.length,
                },
                {
                  id: "api",
                  label: session.t("API Wallets"),
                  count: controls.hlAccounts.length,
                },
                {
                  id: "watch",
                  label: session.t("Watch"),
                  count: session.watchedWallets.length,
                },
                {
                  id: "usage",
                  label: session.t("RPC & Usage"),
                  count: undefined,
                },
              ] as const
            ).map((item) => (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={session.walletSection === item.id}
                className={`wt-subbar-tab${session.walletSection === item.id ? " is-active" : ""}`}
                onClick={() => session.selectWalletSection(item.id)}
              >
                <span>{item.label}</span>
                {item.count !== undefined && (
                  <span className="f-tab-count">{item.count}</span>
                )}
              </button>
            ))}
          </div>
        </div>

        <div className="wt-subbar-actions">
          {session.walletSection === "solana" && session.wallets.length > 0 && (
            <span className="wt-global-total f-mono">
              {`${controls.totalSol.toFixed(2)} SOL`}
              {controls.totalUsd > 0
                ? ` · ${formatUsdValue(controls.totalUsd)}`
                : ""}
            </span>
          )}
          {(session.walletSection === "solana" ||
            session.walletSection === "evm") &&
            session.mainnetLive?.mainnetLiveForbidden && (
              <span
                className="f-pill"
                data-testid="wallets-mainnet-live-pill"
                data-tooltip={session.t("Locked by CLI")}
              >
                {session.t("Mainnet · Locked")}
              </span>
            )}
          {(session.walletSection === "solana" ||
            session.walletSection === "evm") && (
            <button
              type="button"
              className="wt-btn-soft wt-subbar-rpc-btn"
              disabled={session.busy}
              aria-label={session.t("Default RPC")}
              data-tooltip={
                controls.activeRpcConfigured
                  ? `${session.t("Default RPC")}: ${controls.activeRpcHostLabel}`
                  : session.t("Set Default RPC (Helius recommended)")
              }
              onClick={() =>
                session.walletSection === "evm"
                  ? session.setEvmDefaultRpcOpen(true)
                  : session.setGlobalRpcOpen(true)
              }
            >
              <Globe2 size={13} aria-hidden="true" />
              <span
                className={`wt-rpc-dot ${!controls.activeRpcConfigured ? "is-danger" : controls.activeRpcPublic ? "is-warn" : "is-ok"}`}
                aria-hidden="true"
              />
              <span>{controls.shortRpcChipText}</span>
            </button>
          )}
          {controls.vaultLocked ? (
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={session.busy}
              onClick={() =>
                session.setVaultUnlockModal({ open: true, retry: null })
              }
            >
              <LockKeyhole size={13} aria-hidden="true" />
              <span>{session.t("Unlock Vault")}</span>
            </button>
          ) : (
            session.ownerPasswordSet && (
              <button
                type="button"
                className="wt-btn-soft"
                disabled={session.busy}
                data-tooltip={session.t("Lock signer vault")}
                onClick={() => void controls.handleLockVault()}
              >
                <LockKeyhole size={13} aria-hidden="true" />
                <span>{session.t("Lock")}</span>
              </button>
            )
          )}
          <div className="wt-wmenu-wrap" ref={session.toolsMenuRef}>
            <button
              type="button"
              className="wt-btn-soft wt-tools-btn"
              disabled={session.busy}
              aria-label={session.t("Wallet tools")}
              aria-expanded={session.toolsMenuOpen}
              aria-haspopup="menu"
              onClick={() => session.setToolsMenuOpen((v) => !v)}
            >
              <span>{session.t("Tools")}</span>
              <ChevronDown size={13} aria-hidden="true" />
            </button>
            {session.toolsMenuOpen && (
              <div className="wt-wmenu wt-tools-menu" role="menu">
                {session.walletSection === "solana" && (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      session.setToolsMenuOpen(false);
                      session.setBatchOpsState({
                        open: true,
                        tab: "disperse",
                      });
                    }}
                  >
                    <Layers size={13} aria-hidden="true" />
                    <span>{session.t("Batch Ops & Rent Reclaim")}</span>
                  </button>
                )}
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    session.setToolsMenuOpen(false);
                    session.setAddressBookOpen(true);
                  }}
                >
                  <BookOpen size={13} aria-hidden="true" />
                  <span>{session.t("Address Book")}</span>
                </button>
                {session.walletSection === "solana" && (
                  <>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        session.setToolsMenuOpen(false);
                        void controls.actions.handleExportTaxCsv("standard");
                      }}
                    >
                      <Download size={13} aria-hidden="true" />
                      <span>{session.t("Export CSV (Standard)")}</span>
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        session.setToolsMenuOpen(false);
                        void controls.actions.handleExportTaxCsv("koinly");
                      }}
                    >
                      <Download size={13} aria-hidden="true" />
                      <span>{session.t("Export CSV (Koinly)")}</span>
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        session.setToolsMenuOpen(false);
                        void controls.actions.handleExportTaxCsv("cointracker");
                      }}
                    >
                      <Download size={13} aria-hidden="true" />
                      <span>{session.t("Export CSV (CoinTracker)")}</span>
                    </button>
                  </>
                )}
              </div>
            )}
          </div>
        </div>
      </header>
    </>
  );
}
