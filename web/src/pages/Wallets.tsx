import { useUI } from "../ui-preferences";
import { useCore } from "../core";
import { WalletsWorkspace } from "./WalletsWorkspace";
import { useWorkspace } from "../workspace";
import "../wallets.css";

export function Wallets() {
  const core = useCore();
  return core.mode === "ready" ? <WalletsWorkspace /> : <WalletsDisconnected />;
}

function WalletsDisconnected() {
  const { t } = useUI();
  const { openSettingsModal } = useWorkspace();
  return (
    <div className="wt-pane-shell wt-wallets-root">
      <section className="wt-wpanel wt-wempty-hero">
        <h1>{t("Wallets")}</h1>
        <button
          type="button"
          className="wt-btn-rose-sm"
          onClick={() => openSettingsModal("instance")}
        >
          {t("Connection")}
        </button>
      </section>
    </div>
  );
}
