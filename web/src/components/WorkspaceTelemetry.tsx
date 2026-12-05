import { createContext, useContext, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";

interface TelemetrySlotsContextValue {
  leftEl: HTMLDivElement | null;
  rightEl: HTMLDivElement | null;
  setLeftEl: (el: HTMLDivElement | null) => void;
  setRightEl: (el: HTMLDivElement | null) => void;
}

const TelemetrySlotsContext = createContext<TelemetrySlotsContextValue>({
  leftEl: null,
  rightEl: null,
  setLeftEl: () => {},
  setRightEl: () => {},
});

export function WorkspaceTelemetryProvider({
  children,
}: {
  children: ReactNode;
}) {
  const [leftEl, setLeftEl] = useState<HTMLDivElement | null>(null);
  const [rightEl, setRightEl] = useState<HTMLDivElement | null>(null);
  return (
    <TelemetrySlotsContext.Provider
      value={{ leftEl, rightEl, setLeftEl, setRightEl }}
    >
      {children}
    </TelemetrySlotsContext.Provider>
  );
}

export function useWorkspaceTelemetrySlots() {
  return useContext(TelemetrySlotsContext);
}

export function WorkspaceTelemetry({
  left,
  right,
}: {
  left?: ReactNode;
  right?: ReactNode;
}) {
  const { leftEl, rightEl } = useContext(TelemetrySlotsContext);
  return (
    <>
      {left && leftEl ? createPortal(left, leftEl) : null}
      {right && rightEl ? createPortal(right, rightEl) : null}
    </>
  );
}
