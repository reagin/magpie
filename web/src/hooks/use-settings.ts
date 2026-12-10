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

// useSettingSave saves one setting the moment it changes, as magpie's
// settings rows do; the answer is the settings as they now are.
export function useSettingSave() {
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: (change: Partial<Record<Key, unknown>>) => saveSettings(change),
    onMutate: (change) => {
      const was = qc.getQueryData<SettingsState>(settingsKey);
      if (was) qc.setQueryData(settingsKey, { ...was, ...change });
      return { was };
    },
    onSuccess: (st) => qc.setQueryData(settingsKey, st),
    onError: (e, _, ctx) => {
      if (ctx?.was) qc.setQueryData(settingsKey, ctx.was);
      toast.error("保存设置失败", { description: e.message });
    },
  });
  return <K extends Key>(k: K, v: SettingsState[K]) => save.mutate({ [k]: v } as Partial<Record<Key, unknown>>);
}
