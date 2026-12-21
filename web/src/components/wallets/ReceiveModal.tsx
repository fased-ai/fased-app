import { useMemo, useState } from "react";
import { Check, Copy } from "../../icons";
import { Dialog } from "../shared";
import { encodeQrMatrix } from "./wallet-helpers";

function QrSvg({ text, label }: { text: string; label: string }) {
  const byteLen = useMemo(() => new TextEncoder().encode(text).length, [text]);
  const qr = useMemo(
    () => (byteLen > 0 && byteLen <= 78 ? encodeQrMatrix(text) : null),
    [text, byteLen],
  );
  if (!qr) return null;
  const quiet = 2;
  const viewSize = qr.size + quiet * 2;
  return (
    <div className="wt-wqr-box" aria-label={label}>
      <svg
        viewBox={`0 0 ${viewSize} ${viewSize}`}
        width={184}
        height={184}
        shapeRendering="crispEdges"
        role="img"
        aria-label={text}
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
  );
}

export function ReceiveModal({
  name,
  address,
  t,
  onClose,
}: {
  name: string;
  address: string;
  t: (key: string) => string;
  onClose: () => void;
}) {
  const [copied, setCopied] = useState(false);
  async function handleCopyDirect() {
    try {
      await navigator.clipboard.writeText(address);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // ignore clipboard errors
    }
  }

  return (
    <Dialog title={`${t("Receive")} · ${name}`} onClose={onClose}>
      <div className="wt-form-stack">
        <div className="wt-wreceive">
          <QrSvg text={address} label={t("Wallet QR code")} />
          <code className="wt-wreceive-addr f-mono">{address}</code>
          <button
            type="button"
            className="wt-btn-rose"
            onClick={() => void handleCopyDirect()}
          >
            {copied ? (
              <Check size={15} aria-hidden="true" />
            ) : (
              <Copy size={15} aria-hidden="true" />
            )}
            <span>{copied ? t("Copied") : t("Copy address")}</span>
          </button>
        </div>
      </div>
    </Dialog>
  );
}
