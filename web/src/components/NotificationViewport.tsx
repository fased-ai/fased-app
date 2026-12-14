import { ActionGlyph, resolveAlertVisualMeta } from "../notifications-audio";
import { notificationSourceLabel } from "../notifications";
import { useUI } from "../ui-preferences";
import { useOverlayToasts, useWorkspace } from "../workspace";
import { solscanTxUrl } from "./wallets/wallet-helpers";

export function NotificationViewport() {
  const { t } = useUI();
  const { route, navigate } = useWorkspace();
  const { overlayQueue, dismissOverlay, pauseOverlay, resumeOverlay } =
    useOverlayToasts();

  if (overlayQueue.length === 0) return null;

  const normRoute = (r?: string) =>
    (r || "")
      .trim()
      .replace(/^#?\/?/, "")
      .split("?")[0]
      .toLowerCase();
  const curRoute = normRoute(route);
  const canShowAction = (item: (typeof overlayQueue)[number]) => {
    if (item.onAction) return true;
    const target = normRoute(item.actionRoute);
    if (!target) return false;
    if (curRoute === target) return false;
    if (!target.includes("/") && curRoute.startsWith(`${target}/`))
      return false;
    return true;
  };

  const banners = overlayQueue.filter((item) => item.style === "banner");
  const tickers = overlayQueue.filter((item) => item.style === "ticker");
  const toasts = overlayQueue.filter((item) => item.style === "toast");
  const pillsAndCards = overlayQueue.filter(
    (item) => item.style === "pill" || item.style === "action_card",
  );

  const handleAction = (item: (typeof overlayQueue)[number]) => {
    if (item.onAction) {
      item.onAction();
    } else if (item.actionRoute) {
      navigate(item.actionRoute);
    }
    dismissOverlay(item.id);
  };

  return (
    <>
      {banners.length > 0 && (
        <div
          className="f-ntf-banner-host"
          aria-live="assertive"
          aria-label={t("Security alerts")}
        >
          {banners.map((item) => {
            const vis = resolveAlertVisualMeta({
              icon: item.icon,
              category: item.category,
              source: item.source,
              tone: item.tone,
              title: item.title,
            });
            return (
              <div
                key={item.id}
                className={`f-ntf-banner is-${item.tone}`}
                role="alert"
              >
                <ActionGlyph kind={vis.icon} tone={vis.tone} size={13} />
                <div className="f-ntf-copy">
                  <strong>{item.title}</strong>
                  {item.detail && <span>{item.detail}</span>}
                </div>
                {canShowAction(item) && (
                  <button
                    type="button"
                    className="f-ntf-cta"
                    onClick={() => handleAction(item)}
                  >
                    {item.actionLabel || t("Inspect")}
                  </button>
                )}
                <button
                  type="button"
                  className="f-ntf-close"
                  aria-label={t("Dismiss notification")}
                  onClick={() => dismissOverlay(item.id)}
                >
                  ×
                </button>
              </div>
            );
          })}
        </div>
      )}

      {tickers.length > 0 && (
        <div
          className="f-ntf-ticker-host"
          aria-live="polite"
          aria-label={t("Breaking alerts")}
        >
          {tickers.slice(-1).map((item) => (
            <div
              key={item.id}
              className={`f-ntf-ticker is-${item.tone}`}
              role="status"
              onMouseEnter={() => pauseOverlay(item.id)}
              onMouseLeave={() => resumeOverlay(item.id, item.durationMs)}
            >
              <span className="f-ntf-ticker-dot" aria-hidden="true" />
              <span className="f-ntf-source-tag">
                {item.ticker || t(notificationSourceLabel(item.source))}
              </span>
              <span className="f-ntf-ticker-title">{item.title}</span>
              {canShowAction(item) && (
                <button
                  type="button"
                  className="f-ntf-ticker-cta"
                  onClick={() => handleAction(item)}
                >
                  {item.actionLabel || `${t("Read")} →`}
                </button>
              )}
              <button
                type="button"
                className="f-ntf-close"
                aria-label={t("Dismiss notification")}
                onClick={() => dismissOverlay(item.id)}
              >
                ×
              </button>
              {!item.persistent && item.durationMs > 0 && (
                <span
                  className="f-ntf-progress"
                  style={{ animationDuration: `${item.durationMs}ms` }}
                  aria-hidden="true"
                />
              )}
            </div>
          ))}
        </div>
      )}

      {pillsAndCards.length > 0 && (
        <div
          className="f-ntf-pill-host"
          aria-live="polite"
          aria-label={t("Workspace alerts")}
        >
          {pillsAndCards.map((item) => {
            const vis = resolveAlertVisualMeta({
              icon: item.icon,
              category: item.category,
              source: item.source,
              tone: item.tone,
              title: item.title,
            });
            const isCard = item.style === "action_card";
            return (
              <div
                key={item.id}
                className={`${isCard ? "f-ntf-action-card" : "f-ntf-pill"} is-${item.tone}`}
                role={item.tone === "error" || isCard ? "alert" : "status"}
                onMouseEnter={() => {
                  if (!item.persistent) pauseOverlay(item.id);
                }}
                onMouseLeave={() => {
                  if (!item.persistent) resumeOverlay(item.id, item.durationMs);
                }}
              >
                <ActionGlyph kind={vis.icon} tone={vis.tone} size={12} />
                <div className="f-ntf-copy">
                  <div className="f-ntf-head-line">
                    {item.source !== "trade" && (
                      <span className="f-ntf-source-tag">
                        {t(notificationSourceLabel(item.source))}
                      </span>
                    )}
                    <strong>{item.title}</strong>
                  </div>
                  {item.detail && (
                    <span className="f-ntf-detail">{item.detail}</span>
                  )}
                </div>
                {canShowAction(item) && (
                  <button
                    type="button"
                    className={isCard ? "f-ntf-primary-cta" : "f-ntf-cta"}
                    onClick={() => handleAction(item)}
                  >
                    {item.actionLabel || t("Open")}
                  </button>
                )}
                <button
                  type="button"
                  className="f-ntf-close"
                  aria-label={t("Dismiss notification")}
                  onClick={() => dismissOverlay(item.id)}
                >
                  ×
                </button>
              </div>
            );
          })}
        </div>
      )}

      {toasts.length > 0 && (
        <div
          className="wrx-toast-stack f-ntf-toast-stack"
          aria-live="polite"
          aria-label={t("Notifications")}
        >
          {toasts.map((item) => {
            const vis = resolveAlertVisualMeta({
              icon: item.icon,
              category: item.category,
              source: item.source,
              tone: item.tone,
              title: item.title,
            });
            return (
              <div
                key={item.id}
                className={`wrx-settled-toast wrx-stack-toast f-ntf-toast is-${item.tone}`}
                role={item.tone === "error" ? "alert" : "status"}
                onMouseEnter={() => pauseOverlay(item.id)}
                onMouseLeave={() => resumeOverlay(item.id, item.durationMs)}
              >
                <ActionGlyph kind={vis.icon} tone={vis.tone} size={12} />
                <div className="f-ntf-toast-copy">
                  <strong>{item.title}</strong>
                  {(item.detail ||
                    item.txSignature ||
                    (item.source !== "mine" && item.source !== "trade")) && (
                    <span className="f-ntf-toast-meta">
                      {item.source !== "mine" && item.source !== "trade" && (
                        <span className="f-ntf-source-tag">
                          {t(notificationSourceLabel(item.source))}
                        </span>
                      )}
                      {item.detail && <span>{item.detail}</span>}
                      {item.txSignature && (
                        <a
                          href={solscanTxUrl(item.txSignature, "devnet")}
                          target="_blank"
                          rel="noreferrer"
                          className="f-ntf-toast-link"
                        >
                          Tx ↗
                        </a>
                      )}
                    </span>
                  )}
                </div>
                {canShowAction(item) && (
                  <button
                    type="button"
                    className="f-ntf-primary-cta"
                    onClick={() => handleAction(item)}
                  >
                    {item.actionLabel || t("View")}
                  </button>
                )}
                <button
                  type="button"
                  className="f-ntf-close"
                  aria-label={t("Dismiss notification")}
                  onClick={() => dismissOverlay(item.id)}
                >
                  ×
                </button>
                {!item.persistent && item.durationMs > 0 && (
                  <span
                    className="f-ntf-progress"
                    style={{ animationDuration: `${item.durationMs}ms` }}
                    aria-hidden="true"
                  />
                )}
              </div>
            );
          })}
        </div>
      )}
    </>
  );
}
