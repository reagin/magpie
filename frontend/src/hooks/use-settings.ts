import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { appearanceKey, type Appearance, type Theme } from "@/api/appearance.api";
import { mcpKey } from "@/api/mcp.api";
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
    onSuccess: (st) => {
      qc.setQueryData(settingsKey, st);
      // a model or search API set up or off changes the router's tools
      qc.invalidateQueries({ queryKey: mcpKey });
    },
    onError: (e) => toast.error(title, { description: e.message }),
  });
}

type Key = keyof SettingsState & string;

// useSettingSave saves one setting the moment it changes, as magpie's
// settings rows do; the answer is the settings as they now are.
export function useSettingSave() {
  const patch = useSettingsPatch();
  return <K extends Key>(k: K, v: SettingsState[K]) => patch({ [k]: v } as Partial<SettingsState>);
}

// useSettingsPatch saves settings that change together, as one choice
// sets them: shown at once, put back if the save fails.
export function useSettingsPatch() {
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: (change: Partial<Record<Key, unknown>>) => saveSettings(change),
    onMutate: (change) => {
      const was = qc.getQueryData<SettingsState>(settingsKey);
      if (was) qc.setQueryData(settingsKey, { ...was, ...change });
      return { was };
    },
    onSuccess: (st) => {
      qc.setQueryData(settingsKey, st);
      qc.invalidateQueries({ queryKey: mcpKey });
    },
    onError: (e, _, ctx) => {
      if (ctx?.was) qc.setQueryData(settingsKey, ctx.was);
      toast.error("保存设置失败", { description: e.message });
    },
  });
  return (change: Partial<SettingsState>) => save.mutate(change as Partial<Record<Key, unknown>>);
}

// useLookSave saves the page's look, the theme or the accent, to magpie's
// settings: the theme shows at once, the accent's colours as the server
// works them out (internal/admin/appearance.go).
export function useLookSave() {
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: (change: { theme?: Theme; accent?: string }) => saveSettings(change),
    onMutate: (change) => {
      const was = qc.getQueryData<Appearance>(appearanceKey);
      if (was && change.theme) qc.setQueryData(appearanceKey, { ...was, theme: change.theme });
      return { was };
    },
    onSuccess: (st) => {
      qc.setQueryData(settingsKey, st);
      qc.invalidateQueries({ queryKey: appearanceKey });
    },
    onError: (e, _, ctx) => {
      if (ctx?.was) qc.setQueryData(appearanceKey, ctx.was);
      toast.error("保存外观失败", { description: e.message });
    },
  });
  return (change: { theme?: Theme; accent?: string }) => save.mutate(change);
}
