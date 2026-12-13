import { useEffect, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { getModelPrice, setModelPrice, type Price } from "@/api/usage.api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn } from "cn";

const fields: { key: keyof Price; label: string }[] = [
  { key: "input", label: "输入" },
  { key: "output", label: "输出" },
  { key: "cache_read", label: "缓存读取" },
  { key: "cache_write", label: "缓存写入" },
];
type Draft = Record<keyof Price, string>;
const draftOf = (p: Price | null | undefined): Draft => ({ input: p ? String(p.input) : "", output: p ? String(p.output) : "", cache_read: p ? String(p.cache_read) : "", cache_write: p ? String(p.cache_write) : "" });

// ModelPriceDialog sets what a model costs from any provider not priced
// for it, in USD per million tokens: the price its calls are counted at
// when their provider names none. A field left empty takes the maker's
// list price, shown in it; 清除价格 takes the user's away.
export function ModelPriceDialog({ model, onOpenChange }: { model: string | null; onOpenChange: (o: boolean) => void }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["model-price", model], queryFn: ({ signal }) => getModelPrice(model!, signal), enabled: !!model });
  const [draft, setDraft] = useState<Draft>(draftOf(null));
  const [bad, setBad] = useState<keyof Price | null>(null);
  const [saving, setSaving] = useState(false);
  useEffect(() => {
    if (q.data) setDraft(draftOf(q.data.price));
  }, [q.data]);
  const maker = q.data?.maker;

  const save = async (price: Price | null) => {
    if (saving || !q.data) return;
    setSaving(true);
    try {
      await setModelPrice(model!, price);
      onOpenChange(false);
      toast.success(price ? `已设置 ${model} 的价格` : `已清除 ${model} 的价格`);
      void qc.invalidateQueries({ queryKey: ["model-price", model] });
      void qc.invalidateQueries({ queryKey: ["usage"] });
    } catch (e) {
      toast.error("设置价格失败", { description: (e as Error).message });
    } finally {
      setSaving(false);
    }
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const price = {} as Price;
    for (const f of fields) {
      const typed = draft[f.key].trim();
      const v = typed === "" ? (maker?.[f.key] ?? 0) : Number(typed);
      if (!Number.isFinite(v) || v < 0) {
        setBad(f.key);
        document.getElementById(`price-${f.key}`)?.focus();
        toast.error("价格须是不小于 0 的数字");
        return;
      }
      price[f.key] = v;
    }
    setBad(null);
    void save(price);
  };

  return (
    <Dialog open={!!model} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle className="truncate">设置价格 · <span className="font-mono">{model}</span></DialogTitle>
          <DialogDescription>没有为这个模型定价的供应商按这里的价格计费，单位是每百万 token 的美元。</DialogDescription>
        </DialogHeader>
        <form id="price-form" onSubmit={submit} className="flex flex-col divide-y divide-hairline">
          {fields.map((f) => (
            <div key={f.key} className="grid grid-cols-[88px_1fr] items-center gap-3 py-2">
              <Label htmlFor={`price-${f.key}`} className="text-muted-foreground">{f.label}</Label>
              <div className="relative">
                <Input
                  id={`price-${f.key}`}
                  inputMode="decimal"
                  autoComplete="off"
                  value={draft[f.key]}
                  placeholder={maker ? String(maker[f.key]) : "0"}
                  onChange={(e) => {
                    setDraft({ ...draft, [f.key]: e.target.value });
                    if (bad === f.key) setBad(null);
                  }}
                  className={cn("pr-14 tabular-nums", bad === f.key && "border-destructive")}
                />
                <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs text-text-faint">$ / M</span>
              </div>
            </div>
          ))}
        </form>
        <DialogFooter>
          {q.data?.price && <Button type="button" variant="ghost" className="mr-auto text-destructive hover:text-destructive" onClick={() => void save(null)}>清除价格</Button>}
          <Button type="button" variant="ghost" onClick={() => onOpenChange(false)}>取消</Button>
          <Button type="submit" form="price-form">保存</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
