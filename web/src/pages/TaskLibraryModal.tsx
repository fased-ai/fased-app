import { useState } from "react";
import { Dialog } from "../components/shared";
import { Play } from "../icons";
import {
  taskDomainLabel,
  taskExecModeLabel,
  type TaskLibraries,
  type TaskTemplate,
} from "../tasks";
import { useUI } from "../ui-preferences";

type LibraryTab = "templates" | "personas" | "skills";

function formatRiskLabel(risk: string): string {
  const clean = risk.trim().toLowerCase();
  if (!clean) return "";
  return clean.charAt(0).toUpperCase() + clean.slice(1);
}

export function TaskLibraryModal({
  libraries,
  busyTemplateId,
  onUseTemplate,
  onClose,
}: {
  libraries: TaskLibraries | null;
  busyTemplateId: string;
  onUseTemplate: (tpl: TaskTemplate) => Promise<void>;
  onClose: () => void;
}) {
  const { t } = useUI();
  const [tab, setTab] = useState<LibraryTab>("templates");

  const templates = libraries?.templates ?? [];
  const personas = libraries?.personas ?? [];
  const skills = libraries?.skills ?? [];

  return (
    <Dialog
      title={t("Task Templates")}
      onClose={onClose}
      wide
      className="tsk-lib-dialog"
    >
      <div className="tsk-lib-shell">
        <div className="f-tabs tsk-lib-tabs" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={tab === "templates"}
            onClick={() => setTab("templates")}
          >
            {t("Templates")}{" "}
            <span className="f-tab-count">{templates.length}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "personas"}
            onClick={() => setTab("personas")}
          >
            {t("Roles")} <span className="f-tab-count">{personas.length}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "skills"}
            onClick={() => setTab("skills")}
          >
            {t("Skills")} <span className="f-tab-count">{skills.length}</span>
          </button>
        </div>

        <div className="tsk-lib-list f-table">
          {tab === "templates" &&
            templates.map((tpl) => (
              <div key={tpl.id} className="f-row tsk-lib-row">
                <div className="tsk-lib-main">
                  <div className="tsk-lib-title">
                    <strong>{tpl.name}</strong>
                    <span className="f-pill">
                      {t(taskDomainLabel(tpl.goalDomain))}
                    </span>
                    <span className="f-pill">
                      {t(taskExecModeLabel(tpl.execMode))}
                    </span>
                  </div>
                  <p className="tsk-lib-desc">{tpl.description}</p>
                </div>
                <button
                  type="button"
                  className="wt-btn-soft tsk-lib-use"
                  aria-label={`${t("Use template")}: ${tpl.name}`}
                  disabled={busyTemplateId === tpl.id}
                  onClick={() => void onUseTemplate(tpl)}
                >
                  <Play size={12} aria-hidden="true" />
                  <span>{t("Use template")}</span>
                </button>
              </div>
            ))}

          {tab === "personas" &&
            personas.map((persona) => (
              <div key={persona.id} className="f-row tsk-lib-row">
                <div className="tsk-lib-main">
                  <div className="tsk-lib-title">
                    <strong>{persona.name}</strong>
                    {persona.riskProfile && (
                      <span className="f-pill">
                        {formatRiskLabel(persona.riskProfile)}
                      </span>
                    )}
                  </div>
                  <p className="tsk-lib-desc">{persona.role}</p>
                </div>
              </div>
            ))}

          {tab === "skills" &&
            skills.map((skill) => (
              <div key={skill.id} className="f-row tsk-lib-row">
                <div className="tsk-lib-main">
                  <div className="tsk-lib-title">
                    <strong>{skill.name}</strong>
                    <span className="f-pill">
                      {t(taskDomainLabel(skill.goalDomain))}
                    </span>
                  </div>
                  <p className="tsk-lib-desc">{skill.instructions}</p>
                </div>
              </div>
            ))}
        </div>
      </div>
    </Dialog>
  );
}
