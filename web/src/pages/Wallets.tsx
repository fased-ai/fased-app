import { useUI } from "../ui-preferences";
import { Wallet } from "../icons";
import { useCore } from "../core";
import { WalletsWorkspace } from "./WalletsWorkspace";
import { Empty } from "../components/shared";
import { useWorkspace } from "../workspace";

export function Wallets() {
  const core = useCore();
  return core.mode === "ready" ? <WalletsWorkspace /> : <WalletsDisconnected />;
}

function WalletsDisconnected() {
  const { t } = useUI();
  const { openSettingsModal } = useWorkspace();
  return (
    <div className="wallet-workspace">
      <h1 className="sr-only">{t("Wallets")}</h1>
      <section className="panel">
        <Empty
          icon={<Wallet size={26} />}
          title={t("Connect Fased Core to manage wallets")}
        >
          <button
            type="button"
            className="primary"
            onClick={() => openSettingsModal("instance")}
          >
            {t("Connection")}
          </button>
        </Empty>
      </section>
    </div>
  );
}
