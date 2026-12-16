import type { ModelRef } from "@/api/groups.api";
import type { Choice } from "./fields";

// a model as a choice names it: its name, then its provider's
const nameOf = (m: ModelRef) => (m.providerName ? `${m.name} · ${m.providerName}` : m.name);

// modelChoices are the choices of the model a tool runs on: magpie's own
// pick, off where the tool can be, then every model that can do it.
// magpie's pick comes as a model's id or, for search, already as its
// name; an id among the models is named as they are, so every choice in
// the list reads alike.
export function modelChoices(models: ModelRef[], auto: string | undefined, off = true): Choice[] {
  const picked = auto ? models.find((m) => m.id === auto) : undefined;
  // with nothing to pick from, Automatic says so, beside the row's 未配置
  const out: Choice[] = [{ value: "", label: auto ? `自动（${picked ? nameOf(picked) : auto}）` : models.length ? "自动" : "自动（暂无可用模型）" }];
  if (off) out.push({ value: "off", label: "关闭" });
  for (const m of models) out.push({ value: m.id, label: nameOf(m) });
  return out;
}
