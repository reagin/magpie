import type { ModelRef } from "@/api/groups.api";
import type { Choice } from "./fields";

// modelChoices are the choices of the model a tool runs on: magpie's own
// pick, off where the tool can be, then every model that can do it
export function modelChoices(models: ModelRef[], auto: string | undefined, off = true): Choice[] {
  const out: Choice[] = [{ value: "", label: auto ? `自动（${auto}）` : "自动" }];
  if (off) out.push({ value: "off", label: "关闭" });
  for (const m of models) out.push({ value: m.id, label: m.providerName ? `${m.name} · ${m.providerName}` : m.name });
  return out;
}
