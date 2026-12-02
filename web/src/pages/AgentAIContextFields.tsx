import { useUI } from "../ui-preferences";
import type { AIEvidenceSelection, AgentEvidenceView } from "../agents";

export function AgentAIContextFields({
  evidenceSelection,
  evidenceAvailable,
  evidencePreview,
  removeEvidence,
}: {
  evidenceSelection?: AIEvidenceSelection;
  evidenceAvailable: boolean;
  evidencePreview: AgentEvidenceView | null;
  removeEvidence: () => void;
}) {
  const { t: uiText } = useUI();
  if (!evidenceSelection) return null;
  return (
    <details className="composer-context">
      <summary>{uiText("Selected evidence")}</summary>
      <fieldset aria-label={uiText("AI evidence selection")}>
        <legend>{uiText("Selected evidence")}</legend>
        <pre>{JSON.stringify(evidenceSelection, null, 2)}</pre>
        {!evidenceAvailable && (
          <p role="status">
            {uiText("Selected evidence unavailable. Inspect again.")}
          </p>
        )}
        {evidencePreview && (
          <details>
            <summary>{uiText("Inspected record")}</summary>
            <pre>{JSON.stringify(evidencePreview, null, 2)}</pre>
          </details>
        )}
        <button type="button" className="secondary" onClick={removeEvidence}>
          {uiText("Remove evidence")}
        </button>
      </fieldset>
    </details>
  );
}
