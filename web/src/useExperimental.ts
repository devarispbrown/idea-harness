import { useEffect, useState } from "react";
import {
  getExperimental,
  resolveExperimental,
  type ExperimentalEnabled,
  type ExperimentalView,
} from "./experimental";

// useExperimental loads a project's experimental state once per project (and
// again when `refresh` changes, so Settings sees an edit). Until the answer
// arrives nothing experimental is listed; if it cannot be read, everything is,
// so a failed request never hides a user's data.
export function useExperimental(
  projectId: string,
  refresh: unknown = 0,
): { enabled: ExperimentalEnabled; view: ExperimentalView | null | "unavailable" } {
  const [view, setView] = useState<ExperimentalView | null | "unavailable">(null);
  useEffect(() => {
    if (!projectId) return;
    let live = true;
    getExperimental(projectId)
      .then((v) => live && setView(v))
      .catch(() => live && setView("unavailable"));
    return () => {
      live = false;
    };
  }, [projectId, refresh]);
  return { enabled: resolveExperimental(view), view };
}
