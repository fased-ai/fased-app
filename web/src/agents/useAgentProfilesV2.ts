import { useCallback, useEffect, useRef, useState } from "react";
import {
  createAgentProfileV2,
  deleteAgentProfileV2,
  listAgentProfilesV2,
  updateAgentProfileV2,
} from "./agents-v2-api";
import type {
  AgentProfileV2,
  AgentProfileV2Input,
  AgentV2CoreClient,
} from "./agents-v2-types";

const SELECTED_PROFILE_STORAGE_KEY = "fased.selected.profile.v2";

export function useAgentProfilesV2(
  core: AgentV2CoreClient & { mode: string; instanceId: string },
) {
  const [profiles, setProfiles] = useState<AgentProfileV2[]>([]);
  const [selectedProfileId, setSelectedProfileId] = useState<string>(() => {
    try {
      return (
        localStorage.getItem(SELECTED_PROFILE_STORAGE_KEY) ?? "wen-operator"
      );
    } catch {
      return "wen-operator";
    }
  });
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const genRef = useRef(0);

  const refresh = useCallback(async () => {
    if (core.mode !== "ready") {
      setProfiles([]);
      setLoading(false);
      setError("");
      return [] as AgentProfileV2[];
    }
    const gen = ++genRef.current;
    setLoading(true);
    try {
      const next = await listAgentProfilesV2(core);
      if (gen !== genRef.current) return next;
      setProfiles(next);
      setError("");
      setSelectedProfileId((cur) => {
        const valid = next.some((p) => p.id === cur)
          ? cur
          : (next[0]?.id ?? "wen-operator");
        try {
          localStorage.setItem(SELECTED_PROFILE_STORAGE_KEY, valid);
        } catch {}
        return valid;
      });
      return next;
    } catch (e) {
      if (gen === genRef.current) {
        setError(
          e instanceof Error ? e.message : "Could not load agent profiles",
        );
      }
      return [] as AgentProfileV2[];
    } finally {
      if (gen === genRef.current) setLoading(false);
    }
  }, [core.mode, core.instanceId, core.request]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const select = useCallback(async (profileId: string) => {
    if (!profileId) return true;
    setSelectedProfileId(profileId);
    try {
      localStorage.setItem(SELECTED_PROFILE_STORAGE_KEY, profileId);
    } catch {}
    return true;
  }, []);

  const createProfile = useCallback(
    async (input: AgentProfileV2Input) => {
      setBusy(true);
      setError("");
      try {
        const created = await createAgentProfileV2(core, input);
        await refresh();
        await select(created.id);
        return created;
      } catch (e) {
        setError(e instanceof Error ? e.message : "Could not create agent");
        return null;
      } finally {
        setBusy(false);
      }
    },
    [core.request, refresh, select],
  );

  const updateProfile = useCallback(
    async (profileId: string, input: AgentProfileV2Input) => {
      setBusy(true);
      setError("");
      try {
        const updated = await updateAgentProfileV2(core, profileId, input);
        await refresh();
        return updated;
      } catch (e) {
        setError(e instanceof Error ? e.message : "Could not save agent");
        return null;
      } finally {
        setBusy(false);
      }
    },
    [core.request, refresh],
  );

  const deleteProfile = useCallback(
    async (profileId: string) => {
      setBusy(true);
      setError("");
      try {
        await deleteAgentProfileV2(core, profileId);
        await refresh();
        return true;
      } catch (e) {
        setError(e instanceof Error ? e.message : "Could not delete agent");
        return false;
      } finally {
        setBusy(false);
      }
    },
    [core.request, refresh],
  );

  const activeProfile =
    profiles.find((p) => p.id === selectedProfileId) ?? profiles[0] ?? null;

  return {
    profiles,
    profileId: activeProfile?.id ?? selectedProfileId,
    activeProfile,
    loading,
    busy,
    error,
    setError,
    refresh,
    select,
    createProfile,
    updateProfile,
    deleteProfile,
  };
}
