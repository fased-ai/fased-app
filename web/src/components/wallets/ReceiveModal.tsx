import { useMemo, useState } from "react";
import { Check, Copy } from "../../icons";
import { Dialog } from "../shared";
import type { SolanaWallet } from "../../wallets";
import { encodeQrMatrix, networkLabel } from "./wallet-helpers";

export function ReceiveModal({
  wallet,
  t,
  onClose,
}: {
  wallet: SolanaWallet;
  t: (key: string) => string;
  onClose: () => void;
}) {
  const [copied, setCopied] = useState(false);

  const qr = useMemo(
    () => encodeQrMatrix(wallet.publicKey),
    [wallet.publicKey],
  );
  const quiet = 2;
  const viewSize = qr.size + quiet * 2;

  async function handleCopy() {
    try {
      await navigator.clipboard.writeText(wallet.publicKey);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // ignore clipboard errors
    }
  }

  return (
    <Dialog title={`${t("Receive")} · ${wallet.name}`} onClose={onClose}>
      <div className="wt-wreceive">
        <span className="f-pill">{networkLabel(wallet.rpc.cluster)}</span>

        <div className="wt-wqr-box" aria-label={t("Wallet QR code")}>
          <svg
            viewBox={`0 0 ${viewSize} ${viewSize}`}
            width={184}
            height={184}
            shapeRendering="crispEdges"
            role="img"
            aria-label={wallet.publicKey}
          >
            <rect width={viewSize} height={viewSize} className="wt-wqr-bg" />
            {qr.modules.map((dark, idx) => {
              if (!dark) return null;
              const r = Math.floor(idx / qr.size);
              const c = idx % qr.size;
              return (
                <rect
                  key={idx}
                  x={c + quiet}
                  y={r + quiet}
                  width={1}
                  height={1}
                  className="wt-wqr-fg"
                />
              );
            })}
          </svg>
        </div>

        <code className="wt-wreceive-addr f-mono">{wallet.publicKey}</code>

        <button
          type="button"
          className="wt-btn-rose"
          onClick={() => void handleCopy()}
        >
          {copied ? (
            <Check size={15} aria-hidden="true" />
          ) : (
            <Copy size={15} aria-hidden="true" />
          )}
          <span>{copied ? t("Copied") : t("Copy address")}</span>
        </button>
      </div>
    </Dialog>
  );
}
