import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { getSettings, saveSettings, settingsKey, type SettingsState } from "@/api/settings.api";

export function useSettings() {
  return useQuery({ queryKey: settingsKey, queryFn: ({ signal }) => getSettings(signal) });
}

// useSettingsChange runs a change of the settings saved by a route of its
// own, whose answer is the settings as they now are.
export function useSettingsChange<A>(title: string, fn: (a: A) => Promise<SettingsState>) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: (st) => qc.setQueryData(settingsKey, st),
    onError: (e) => toast.error(title, { description: e.message }),
  });
}

type Key = keyof SettingsState & string;

// useSettingsDraft holds a form's changes until they are saved together:
// value reads the draft over what is saved, and changed counts the keys
// that differ from it.
export function useSettingsDraft(saved: SettingsState | undefined) {
  const [draft, setDraft] = useState<Partial<Record<Key, unknown>>>({});
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: () => saveSettings(draft),
    onSuccess: (st) => {
      qc.setQueryData(settingsKey, st);
      setDraft({});
      toast.success("设置已保存");
    },
    onError: (e) => toast.error("保存设置失败", { description: e.message }),
  });
  const changed = useMemo(
    () => Object.keys(draft).filter((k) => saved && JSON.stringify(draft[k as Key]) !== JSON.stringify(saved[k as Key])) as Key[],
    [draft, saved],
  );
  return {
    value<K extends Key>(k: K): SettingsState[K] | undefined {
      return (k in draft ? draft[k] : saved?.[k]) as SettingsState[K] | undefined;
    },
    set<K extends Key>(k: K, v: SettingsState[K]) {
      setDraft((d) => ({ ...d, [k]: v }));
    },
    isChanged: (k: Key) => changed.includes(k),
    changed: changed.length,
    discard: () => setDraft({}),
    save: () => save.mutate(),
    saving: save.isPending,
  };
}

export type SettingsDraft = ReturnType<typeof useSettingsDraft>;
