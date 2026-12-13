import { useState, type ReactNode } from "react";
import { Check, Plus, RotateCcw, Trash2 } from "../../icons";
import "./TerminalTemplatesPopover.css";

export interface BuiltinTemplateItem {
  id: string;
  label: string;
  description: string;
  active: boolean;
  testId?: string;
}

export interface CustomTemplateItem {
  id: string;
  name: string;
  meta?: string;
  testId?: string;
  deleteTestId?: string;
}

export interface TerminalTemplatesPopoverProps {
  t: (key: string) => string;
  menuTestId?: string;
  resetTestId?: string;
  customListTestId?: string;
  saveBtnTestId?: string;
  saveInputTestId?: string;
  saveSubmitTestId?: string;
  defaultCustomName?: string;
  builtIn: BuiltinTemplateItem[];
  customTemplates?: CustomTemplateItem[];
  onSelectBuiltIn: (id: string) => void;
  onResetLayout?: () => void;
  onApplyCustomTemplate?: (id: string) => void;
  onDeleteCustomTemplate?: (id: string) => void;
  onSaveCustomTemplate?: (name: string) => void;
  footer?: ReactNode;
}

export function TerminalTemplatesPopover({
  t,
  menuTestId,
  resetTestId,
  customListTestId,
  saveBtnTestId,
  saveInputTestId,
  saveSubmitTestId,
  defaultCustomName = "Custom",
  builtIn,
  customTemplates = [],
  onSelectBuiltIn,
  onResetLayout,
  onApplyCustomTemplate,
  onDeleteCustomTemplate,
  onSaveCustomTemplate,
  footer,
}: TerminalTemplatesPopoverProps) {
  const [saveOpen, setSaveOpen] = useState(false);
  const [saveDraft, setSaveDraft] = useState("");

  const showCustomSection =
    Boolean(onSaveCustomTemplate) ||
    Boolean(onApplyCustomTemplate) ||
    customTemplates.length > 0;

  return (
    <div
      className="fased-tpl-popover"
      role="menu"
      data-testid={menuTestId}
      aria-label={t("Templates")}
    >
      <div className="fased-tpl-section-head">
        <strong>{t("Templates")}</strong>
        {onResetLayout && (
          <button
            type="button"
            className="fased-tpl-reset-btn"
            data-testid={resetTestId}
            onClick={onResetLayout}
          >
            <RotateCcw size={11} aria-hidden="true" />
            <span>{t("Reset layout")}</span>
          </button>
        )}
      </div>

      <div className="fased-tpl-grid">
        {builtIn.map((tpl) => (
          <button
            key={tpl.id}
            type="button"
            role="menuitemradio"
            aria-checked={tpl.active}
            data-testid={tpl.testId}
            className={`fased-tpl-row ${tpl.active ? "is-selected" : ""}`}
            onClick={() => onSelectBuiltIn(tpl.id)}
          >
            <span className="fased-tpl-row-head">
              <strong>{tpl.label}</strong>
              {tpl.active && <Check size={12} aria-hidden="true" />}
            </span>
            <small>{tpl.description}</small>
          </button>
        ))}
      </div>

      {showCustomSection && (
        <>
          <div className="fased-tpl-divider" />
          <div className="fased-tpl-section-head">
            <span className="fased-tpl-section-label">{t("Custom")}</span>
            {customTemplates.length > 0 && (
              <span className="fased-tpl-hint f-mono">
                {customTemplates.length}
              </span>
            )}
          </div>
          {customTemplates.length === 0 ? (
            <div className="fased-tpl-empty">{t("No saved templates")}</div>
          ) : (
            <div
              className="fased-tpl-custom-list"
              data-testid={customListTestId}
            >
              {customTemplates.map((tpl) => (
                <div key={tpl.id} className="fased-tpl-saved-row">
                  <button
                    type="button"
                    role="menuitem"
                    className="fased-tpl-saved-pick"
                    data-testid={tpl.testId}
                    onClick={() => onApplyCustomTemplate?.(tpl.id)}
                  >
                    <span>{tpl.name}</span>
                    {tpl.meta && (
                      <span className="fased-tpl-hint f-mono">{tpl.meta}</span>
                    )}
                  </button>
                  {onDeleteCustomTemplate && (
                    <button
                      type="button"
                      className="fased-tpl-mini-icon"
                      data-testid={tpl.deleteTestId}
                      aria-label={`${t("Delete")} ${tpl.name}`}
                      title={t("Delete")}
                      onClick={() => onDeleteCustomTemplate(tpl.id)}
                    >
                      <Trash2 size={12} aria-hidden="true" />
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}
          {onSaveCustomTemplate &&
            (!saveOpen ? (
              <button
                type="button"
                className="fased-tpl-save-trigger"
                data-testid={saveBtnTestId}
                onClick={() => {
                  setSaveDraft(defaultCustomName);
                  setSaveOpen(true);
                }}
              >
                <Plus size={12} aria-hidden="true" />
                <span>{t("Save as template...")}</span>
              </button>
            ) : (
              <form
                className="fased-tpl-inline-form"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (saveDraft.trim()) {
                    onSaveCustomTemplate(saveDraft.trim());
                  }
                  setSaveDraft("");
                  setSaveOpen(false);
                }}
              >
                <input
                  value={saveDraft}
                  onChange={(e) => setSaveDraft(e.target.value)}
                  maxLength={48}
                  autoFocus
                  data-testid={saveInputTestId}
                  aria-label={t("Save as template...")}
                />
                <button
                  type="submit"
                  className="wt-btn-ghost"
                  data-testid={saveSubmitTestId}
                  aria-label={t("Save")}
                >
                  <Check size={12} aria-hidden="true" />
                </button>
              </form>
            ))}
        </>
      )}

      {footer && <div className="fased-tpl-footer">{footer}</div>}
    </div>
  );
}
