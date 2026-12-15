import { useState } from "react";
import { toast } from "sonner";
import { post } from "@/api/client";
import { said, took } from "./base-url-field";

type Result = { ok: boolean; ms?: number; status?: number; error?: string; protocol?: string; queued?: string };
type KeyTest = { id: string; name: string; results: Result[] };
// a model's test as a chip shows it: null while it is asked. Asked on
// every key, it answered when any key did, and misses names each key that
// didn't, with why.
export type Tested = (Result & { misses?: { key: string; why: string }[] }) | null;

// byModel is every key's answers as one per model: answered by the
// fastest key that answered, else as the first key was refused
function byModel(keys: KeyTest[], ids: string[]): NonNullable<Tested>[] {
  return ids.map((_, i) => {
    const answered = keys.filter((k) => k.results[i]?.ok).sort((a, b) => (a.results[i].ms ?? 0) - (b.results[i].ms ?? 0));
    const misses = keys.filter((k) => !k.results[i]?.ok).map((k) => ({ key: k.name, why: said(k.results[i] ?? {}) }));
    return { ...(answered[0]?.results[i] ?? keys[0]?.results[i] ?? { ok: false }), misses };
  });
}

// keysSaid is what a test of every key says of the keys: each that
// answered no model, with why, and each that left models unanswered,
// with which; none when every key answered every model
function keysSaid(keys: KeyTest[], ids: string[]): string[] {
  return keys.flatMap((k) => {
    const missed = ids.filter((_, i) => !k.results[i]?.ok);
    if (!missed.length) return [];
    if (missed.length === ids.length) return [`${k.name}：没有模型响应 · ${said(k.results[0] ?? {})}`];
    return [`${k.name} 没有响应 ${missed.join("、")}`];
  });
}

// useModelTests sends models a test each, as the form posts them (body),
// keeps each model's answer for its chip and says the outcome in a toast.
// every asks each model on every key that is on, the answer then by key.
export function useModelTests(body: () => Record<string, unknown>) {
  const [tests, setTests] = useState<Record<string, Tested>>({});
  const [testing, setTesting] = useState(false);

  const test = async (ids: string[], every = false) => {
    setTests((was) => ({ ...was, ...Object.fromEntries(ids.map((id) => [id, null])) }));
    if (ids.length > 1) setTesting(true);
    try {
      const r = await post<{ results?: Result[]; keys?: KeyTest[] }>("provider/test", { ...body(), run: Math.random().toString(36).slice(2), test: ids, ...(every ? { every: true } : {}) });
      const results = r.keys ? byModel(r.keys, ids) : (r.results ?? []);
      setTests((was) => ({ ...was, ...Object.fromEntries(ids.map((id, i) => [id, results[i] ?? null])) }));
      const bad = results.filter((x) => !x.ok);
      if (r.keys) {
        const lines = keysSaid(r.keys, ids);
        if (!lines.length) toast.success(`${ids.length} 个模型在 ${r.keys.length} 个密钥上都有响应`);
        else toast.error(`${r.keys.length} 个密钥中有 ${lines.length} 个没有响应全部模型`, { description: lines.join("；") });
      } else if (ids.length === 1) {
        const x = results[0];
        if (x.ok) toast.success(`${ids[0]}：${took(x.ms)}内响应`);
        else toast.error(`${ids[0]} 没有响应`, { description: said(x) });
      } else if (bad.length) {
        const i = results.findIndex((x) => !x.ok);
        toast.error(`${ids.length} 个模型中有 ${bad.length} 个没有响应`, { description: `${ids[i]}：${said(results[i])}` });
      } else toast.success(`${ids.length} 个模型全部可用`);
    } catch (e) {
      setTests((was) => Object.fromEntries(Object.entries(was).filter(([id]) => !ids.includes(id))));
      toast.error("测试模型失败", { description: e instanceof Error ? e.message : String(e) });
    } finally {
      setTesting(false);
    }
  };

  return { tests, testing, test };
}

// testLine is a model's test as its chip's tooltip says it
export function testLine(t: Tested): string[] {
  if (!t) return ["测试中…"];
  if (t.queued) return [`在供应商处排队，尚未响应：${t.queued}`];
  const misses = (t.misses ?? []).map((m) => `${m.key} 没有响应：${m.why}`);
  if (t.ok) return [`${took(t.ms)}内响应`, ...misses];
  return misses.length ? misses : [said(t)];
}
