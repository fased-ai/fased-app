import { Download } from "../icons";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";

export function ShellFooterVersion() {
  const { core, appUpdate, openSettingsModal } = useWorkspace();
  const { t } = useUI();

  if (!core.version && !appUpdate.available) return null;

  const updateTip = appUpdate.latestVersion
    ? `${t("Update available")}: v${appUpdate.latestVersion}`
    : t("Update available");

  return (
    <span className="shell-footer-ver-group">
      {appUpdate.available && (
        <button
          type="button"
          className="shell-update-alert"
          aria-label={updateTip}
          title={updateTip}
          onClick={() => openSettingsModal("updates")}
        >
          <Download size={12} aria-hidden="true" />
          <span>{t("Update")}</span>
        </button>
      )}
      {core.version && (
        <button
          type="button"
          className="shell-footer-version"
          title={`Fased v${core.version} · ${t("Updates")}`}
          onClick={() => openSettingsModal("updates")}
        >
          v{core.version}
        </button>
      )}
    </span>
  );
}
