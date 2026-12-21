import {
  createContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useCore } from "./core";
import { FasedStreamClient } from "./stream-store";
export const WorkspaceStreamContext = createContext<FasedStreamClient | null>(
  null,
);
export function WorkspaceStreamProvider({ children }: { children: ReactNode }) {
  const core = useCore();
  const [client] = useState(() => new FasedStreamClient());
  const attached = useRef(false);
  useEffect(() => {
    attached.current = true;
    return () => {
      attached.current = false;
      // Strict Mode immediately reattaches the same client during its effect probe.
      queueMicrotask(() => {
        if (!attached.current) client.dispose();
      });
    };
  }, [client]);
  useEffect(() => {
    client.setCore({
      mode: core.mode,
      request: core.request,
      streamGet: core.streamGet,
    });
  }, [client, core.mode, core.request, core.streamGet]);
  return (
    <WorkspaceStreamContext.Provider value={client}>
      {children}
    </WorkspaceStreamContext.Provider>
  );
}
