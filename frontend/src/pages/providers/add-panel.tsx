import { useMemo, useState, type ReactNode } from "react";
import type { Preset, ProvidersState } from "@/api/providers.api";
import { ProviderIcon } from "@/components/provider-icon";
import { cn } from "cn";
import { PresetAdder } from "./editor";
import { SignInBox, accountsOf, offered, subscriptions, useSignIn } from "./sign-in";

function Grid({ title, note, children }: { title: string; note: string; children: ReactNode }) {
  return (
    <section className="@container flex flex-col gap-1">
      <div className="flex items-baseline gap-2 px-1.5 pt-1">
        <span className="text-ctl font-semibold">{title}</span>
        <span className="text-sub text-muted-foreground">{note}</span>
      </div>
      {/* as many columns as its own width holds names in */}
      <div className="grid grid-cols-1 gap-x-4 @md:grid-cols-2 @2xl:grid-cols-3 @5xl:grid-cols-4">{children}</div>
    </section>
  );
}

// Item is a row of the sheet; one already added carries a green dot
function Item({ icon, name, added, on, title, onClick }: { icon: string; name: string; added?: boolean; on?: boolean; title?: string; onClick: () => void }) {
  return (
    <button type="button" title={title} aria-pressed={on || undefined} onClick={onClick} className={cn("flex h-[27px] min-w-0 cursor-pointer items-center gap-2.5 rounded-md px-1.5 text-left text-sm outline-none select-none hover:bg-pill focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11", on && "bg-primary-soft hover:bg-primary-soft")}>
      <ProviderIcon name={icon} className="size-4" />
      <span className="min-w-0 truncate">{name}</span>
      {added && <span aria-label="已添加" className="size-1.5 shrink-0 rounded-full bg-success" />}
    </button>
  );
}

// a row names a preset without the long part its title tells
const shortName = (name: string) => name.replace(/\s*[(（][^()（）]*[)）]\s*$/, "") || name;
const hostOf = (url?: string) => {
  try {
    return url ? new URL(url).host : "";
  } catch {
    return "";
  }
};

// AddPanel is magpie's Add provider: subscriptions to sign in to, and
// vendors' and relays' APIs to give a key, searched together; or a
// custom provider by its address.
export function AddPanel({ state, query, onOpen, onAdded }: { state: ProvidersState; query: string; onOpen: (id: string) => void; onAdded: () => void }) {
  const { presets, providers } = state;
  const [adding, setAdding] = useState<string | null>(null);
  const signIn = useSignIn(onAdded);

  const byID = useMemo(() => new Map(presets.map((p) => [p.id, p])), [presets]);
  // a vendor's China endpoint is a preset of its own, id-cn beside the global one
  const chinaOf = (p: Preset) => byID.get(`${p.id}-cn`);
  const globalOf = (p: Preset) => (p.id.endsWith("-cn") ? byID.get(p.id.slice(0, -3)) : undefined);
  const pairOf = (p: Preset) => {
    const g = globalOf(p) ?? p, c = chinaOf(g);
    return c ? [g, c] : null;
  };
  // the provider made from a preset, which may not have the preset's id
  const made = (p: Preset) => providers.find((x) => x.preset === p.id) ?? providers.find((x) => x.id === p.id);

  const q = query.trim().toLowerCase();
  const match = (p: Preset) => !q || [p.name, p.id, ...(chinaOf(p) ? [chinaOf(p)!.name] : [])].some((n) => n.toLowerCase().includes(q));
  // the China ones go in their global one's row
  const listed = (kind: Preset["kind"]) => presets.filter((p) => p.kind === kind && !globalOf(p) && match(p));
  const vendors = listed("vendor");
  const relays = listed("relay");
  // the one being signed in to stays listed whatever the search
  const subs = subscriptions.filter((s) => offered(state, s) && (!q || s.name.toLowerCase().includes(q) || s.agent.includes(q) || "subscription".includes(q) || "订阅".includes(q) || signIn.signing?.sub.agent === s.agent));
  const subTile = (s: (typeof subscriptions)[number]) => {
    const n = accountsOf(providers, s.agent);
    const title = [`${s.name} 订阅 · ${s.plans}`, s.hint, n ? (s.single ? "已登录 · 点击切换账号" : `${n} 个账号 · 点击再添加一个账号`) : ""].filter(Boolean).join("\n");
    return <Item key={s.agent} icon={s.icon} name={shortName(s.name)} added={n > 0} on={signIn.signing?.sub.agent === s.agent} title={title} onClick={() => signIn.begin(s, { where: true })} />;
  };

  const tile = (p: Preset) => {
    const both = pairOf(p) ?? [p];
    const next = both.find((x) => !x.added);
    const added = both.some((x) => x.added);
    const title = pairOf(p)
      ? both.map((x, i) => `${i ? "中国" : "国际"} ${hostOf(x.chat || x.responses || x.anthropic)}${x.added ? " · 已添加" : ""}`).join("\n")
      : added ? `${p.name} 已添加 — 点击打开` : `${p.short ? `${p.name} · ` : ""}${p.note ?? hostOf(p.chat || p.responses || p.anthropic)}`;
    return (
      <Item
        key={p.id}
        icon={p.icon || "generic"}
        name={pairOf(p) ? shortName(p.short || p.name) : p.short || p.name}
        added={added}
        title={title}
        onClick={() => {
          if (next) return setAdding(next.id);
          const have = made(p);
          if (have) onOpen(have.id);
        }}
      />
    );
  };

  const adder = adding ? byID.get(adding) ?? null : null;

  return (
    <section className="flex flex-col gap-2">

      {subs.length > 0 && (
        <Grid title="订阅" note="登录即可，无需密钥">
          {subs.map(subTile)}
        </Grid>
      )}
      {signIn.signing && <SignInBox {...signIn} signing={signIn.signing} />}
      {vendors.length > 0 && <Grid title="供应商" note="模型厂商的 API">{vendors.map(tile)}</Grid>}
      {relays.length > 0 && <Grid title="中转" note="转发多家模型的服务">{relays.map(tile)}</Grid>}
      {!subs.length && !vendors.length && !relays.length && <p className="py-6 text-center text-xs text-muted-foreground">没有匹配的供应商</p>}

      <PresetAdder preset={adder} pair={adder ? pairOf(adder) : null} onPreset={setAdding} onClose={() => setAdding(null)} onAdded={onAdded} />
    </section>
  );
}
