import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { post } from "@/api/client";
import { providersKey, setProviderOn, type Provider, type ProvidersState } from "@/api/providers.api";
import { MotionRoot } from "@/components/dialog-motion";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { cn } from "cn";
import { subscriptions, useSignIn, type SignInState, type Sub } from "../sign-in";
import { useProviderChange } from "../use-providers";
import { AccountsField } from "./accounts-field";
import { AdvancedSection, EndpointsSection, advancedFields, advancedSet, endpointsSet, takesBalanceQuery } from "./advanced-section";
import { BaseUrlField } from "./base-url-field";
import { ProviderIcon } from "@/components/provider-icon";
import { KeyInput, hostOf } from "./key-input";
import { draftOf, same, saveBody, servedIds, type Draft, type EditorProvider } from "./draft";
import { IconField } from "./icon-field";
import { KeysField } from "./keys-field";
import { MediaFields } from "./media-fields";
import { ModelsField, modelsHint } from "./models-field";
import { NewModelsField } from "./new-models-field";
import { EdInput, EditorShell, Field, FieldRule, Hint, TextButton } from "@/components/editor-dialog";

const slug = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");

type Say = { text: string; kind: "err" | "warn" };

// the site the header links to: the vendor's, else where its API is
function siteOf(p: Provider, d: Draft): string {
  const at = p.website || d.chat || d.anthropic || d.responses || d.gemini || d.decide;
  try {
    return at ? new URL(at).origin : "";
  } catch {
    return "";
  }
}

type Props = {
  p: EditorProvider;
  // copy: the form adds a new provider from p's settings (Duplicate);
  // new: a custom provider of the user's own, p a blank one
  mode?: "copy" | "new";
  all: Provider[];
  onClose: () => void;
  onRemove: (p: Provider) => void;
  onDuplicate: (p: Provider) => void;
  // onAdded: after a copy or a new one is added, beside onClose
  onAdded?: () => void;
};

// Editor is a provider's editor, as magpie's own window draws it: its
// name, URL, keys, icon and models, Advanced and More endpoints folded
// under them, and Save in the bar at its foot. It also adds one: a copy
// of a saved provider, or a custom one from nothing.
function Editor({ p, mode, all, onClose, onRemove, onDuplicate, onAdded }: Props) {
  const qc = useQueryClient();
  const copy = mode === "copy";
  const fresh = mode === "new";
  const adding = copy || fresh;
  const custom = !p.preset && !p.account;
  // the form as it opened, what Cancel and the dirty check compare with
  const [base] = useState(() => draftOf(p));
  const [draft, setDraft] = useState<Draft>(() => (copy ? { ...base, id: slug(`${p.name} copy`), name: `${p.name} 副本` } : base));
  const set = (d: Partial<Draft>) => setDraft((x) => ({ ...x, ...d }));
  const dirty = copy || !same(draft, base);
  const [adv, setAdv] = useState(() => base.noQueue || advancedSet(base, takesBalanceQuery(p, custom)));
  const [more, setMore] = useState(() => endpointsSet(base));
  const [say, setSay] = useState<Say | null>(null);
  // the field a Save stopped at, a new object each Save so a second one focuses it again
  const [bad, setBad] = useState<{ field: string } | null>(null);
  const [iconNote, setIconNote] = useState<Say | null>(null);
  const body = useRef<HTMLDivElement>(null);
  // a subscription's sign-in and a new key's row: started from the foot,
  // drawn in their fields
  const sub = p.account ? subscriptions.find((s) => s.agent === p.account!.agent) : undefined;
  const signIn = useSignIn(() => {});
  const [addingKey, setAddingKey] = useState(false);

  const toggle = useProviderChange<boolean>("切换供应商失败", (on) => setProviderOn(p.id, on));
  const save = useMutation({
    mutationFn: (b: Record<string, unknown>) => post<ProvidersState>("provider/save", b),
    onSuccess: (st) => {
      qc.setQueryData(providersKey, st);
      toast.success(adding ? `已添加 ${draft.name || draft.id}` : `已保存 ${draft.name || draft.id}`);
      onClose();
      if (adding) onAdded?.();
    },
    onError: (e) => setSay({ text: `${adding ? "添加" : "保存"}失败：${e.message}`, kind: "err" }),
  });

  // the field at fault: its border marked, focused once it is drawn
  useEffect(() => {
    if (!bad) return;
    const el = body.current?.querySelector<HTMLElement>(`[data-field="${bad.field}"]`);
    el?.setAttribute("aria-invalid", "true");
    el?.focus();
    el?.scrollIntoView({ block: "nearest" });
  }, [bad, adv]);

  const fault = (e: { field?: string; message: string }) => {
    if (e.field && advancedFields.includes(e.field)) setAdv(true);
    setBad(e.field ? { field: e.field } : null);
    setSay({ text: e.message, kind: "warn" });
  };
  // typing clears what the last Save said
  const typed = () => {
    if (!say && !bad) return;
    body.current?.querySelectorAll("[aria-invalid]").forEach((el) => el.removeAttribute("aria-invalid"));
    setBad(null);
    setSay(null);
  };

  const submit = () => {
    if (save.isPending) return;
    if (adding && !draft.name.trim()) return fault({ field: "name", message: "先起个名字" });
    if (adding && custom && !(draft.chat || draft.responses || draft.anthropic || draft.gemini || draft.decide).trim()) return fault({ field: "base-url", message: "需要填写 Base URL" });
    const r = saveBody(p, draft, custom);
    if (r.error) return fault(r.error);
    const b = r.body!;
    if (adding) {
      delete b.from;
      // a new one's id: the one typed, else what its name slugs to, made free by magpie
      Object.assign(b, { id: slug(draft.id) || slug(draft.name), new: true }, copy ? { copyOf: p.id } : {});
    }
    setSay(null);
    save.mutate(b);
  };

  const site = siteOf(p, draft);
  const id = slug(draft.id) || p.id;
  const sayOf = say ?? iconNote;

  return (
    <EditorShell
      icon={<ProviderIcon name={draft.icon || p.icon || "generic"} className="size-5 shrink-0" />}
      title={fresh ? "自定义供应商" : copy ? `添加 ${draft.name || "供应商"}` : draft.name || p.name}
      site={fresh ? "" : p.website || site}
      siteText={hostOf(site || p.website || "")}
      headEnd={
        !adding && (
          <Switch
            checked={!p.off}
            onCheckedChange={(on) => toggle.mutate(on)}
            aria-label={`使用 ${p.name}`}
            title={p.off ? "已关闭：不向 Agent 提供其模型，也不向它发请求。密钥和设置保留，开启即可恢复使用。" : "已开启 · 关闭后不再向 Agent 提供其模型，密钥和设置保留"}
          />
        )
      }
      dirty={dirty}
      discardName={draft.name || p.name || "新的供应商"}
      onClose={onClose}
      bodyRef={body}
      onBodyInput={typed}
      foot={(leave) => (
        <>
          {!adding && <TextButton tone="danger" className="-ml-[7px]" onClick={() => onRemove(p)}>移除</TextButton>}
          {!adding && (
            <TextButton title={`以 ${p.name} 的地址、密钥、请求头、模型和余额设置新建一个供应商，添加前可修改`} onClick={() => leave(() => onDuplicate(p))}>
              复制
            </TextButton>
          )}
          {!adding && sub && !signIn.signing && <AddAccount sub={sub} signIn={signIn} />}
          {!adding && !p.account && !addingKey && <TextButton title="添加一个密钥" onClick={() => setAddingKey(true)}>添加</TextButton>}
          <span role="status" className={cn("min-w-0 flex-1 truncate text-xs", sayOf?.kind === "err" ? "text-destructive" : "text-warning")} title={sayOf?.text}>
            {sayOf?.text}
          </span>
          <TextButton onClick={() => leave(onClose)}>{dirty || adding ? "取消" : "关闭"}</TextButton>
          <TextButton tone="primary" aria-busy={save.isPending || undefined} onClick={submit} className="px-2.5">
            {save.isPending ? (adding ? "添加中…" : "保存中…") : adding ? "添加" : "保存"}
          </TextButton>
        </>
      )}
    >
      <Field label="名称">
        <EdInput data-field="name" autoFocus={adding} value={draft.name} placeholder={fresh ? "例如 My Relay" : p.name} onChange={(e) => set({ name: e.target.value })} />
      </Field>
      {!fresh && (
        <Field label="ID" hint={`Agent 里按 ${id}/… 选它的模型`}>
          <EdInput data-field="id" className="font-mono text-[12px]" value={draft.id} placeholder={copy ? slug(draft.name) : p.id} onChange={(e) => set({ id: e.target.value })} />
          {/* what a rename reaches, in sight while it is one */}
          {!copy && id !== p.id && <Hint>使用 {p.id} 的 Agent 和路由分组会一并切换到 {id}</Hint>}
        </Field>
      )}
      {custom && (
        <Field label="Base URL">
          <BaseUrlField id={p.id} draft={draft} set={set} picked={servedIds(p, draft)} keySet={p.key.set} />
        </Field>
      )}
      {p.account ? (
        <Field label="账号"><AccountsField p={p} signIn={signIn} /></Field>
      ) : adding ? (
        <Field label="API 密钥">
          <KeyInput value={draft.key} onChange={(key) => set({ key })} placeholder={copy ? `留空则沿用 ${p.name} 的密钥` : "粘贴 API 密钥"} />
        </Field>
      ) : (
        <Field label="账号" hint="勾选要使用的密钥：请求先走第一个，额度用完或被限流时由下一个接上">
          <KeysField p={p} adding={addingKey} onAdding={setAddingKey} />
        </Field>
      )}
      {custom && (
        <Field label="图标">
          <IconField
            icon={draft.icon}
            name={draft.name || p.name}
            base={draft.chat || draft.anthropic || draft.responses || draft.gemini || draft.decide}
            presetIcons={all.map((x) => x.icon)}
            onIcon={(icon, from) => set({ icon, iconFrom: from })}
            onNote={(text, kind = "warn") => setIconNote(text ? { text, kind } : null)}
          />
        </Field>
      )}
      {/* who it is and how to reach it above, what it serves below */}
      <FieldRule />
      {fresh ? (
        <Field label="模型" hint="可选：用「获取模型」从供应商列表中勾选，或直接填写模型 ID；不选则保存后自动获取模型列表">
          <NewModelsField draft={draft} set={set} onNote={(text) => setSay({ text, kind: "warn" })} />
        </Field>
      ) : (
        <Field label="模型" hint={modelsHint(draft)}>
          <ModelsField p={p} draft={draft} set={set} copy={copy} />
        </Field>
      )}
      {!adding && <MediaFields p={p} draft={draft} set={set} />}
      {/* a preset's addresses are its vendor's: shown, not edited */}
      {!custom && !p.account && <EndpointsRow p={p} />}
      <AdvancedSection p={p} all={all} draft={draft} set={set} custom={custom} open={adv} onOpenChange={setAdv} />
      {/* other addresses, the models list's and the media one: a custom provider's own */}
      {custom && <EndpointsSection draft={draft} set={set} custom={custom} open={more} onOpenChange={setMore} />}
    </EditorShell>
  );
}

// AddAccount is Add in the editor's foot: a subscription's sign-in,
// beside it, for Claude, a setup-token's; one that holds a single account
// (Cursor) signs in to another in its place
function AddAccount({ sub, signIn }: { sub: Sub; signIn: SignInState }) {
  const words = sub.single ? "换一个账号登录" : "添加";
  const what = sub.single ? undefined : `添加一个 ${sub.name} 账号`;
  if (sub.agent !== "claude")
    return (
      <TextButton title={what} onClick={() => signIn.begin(sub, { where: true })}>
        {words}
      </TextButton>
    );
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <TextButton title={what}>{words}</TextButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start">
        <DropdownMenuItem onSelect={() => signIn.begin(sub, { where: true })}>在浏览器中登录</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => signIn.ask(sub, "token")}>用 setup-token 添加…</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// EndpointsRow is a preset's addresses, by protocol, as the original's
// read-only Endpoints row lists them
function EndpointsRow({ p }: { p: EditorProvider }) {
  const rows = ([["OpenAI", p.chat], ["Responses", p.responses], ["Anthropic", p.anthropic], ["Gemini", p.gemini]] as const).filter(([, url]) => url);
  if (!rows.length) return null;
  return (
    <Field label="端点">
      <div className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-3 gap-y-1 pt-[3px] text-xs">
        {rows.map(([name, url]) => (
          <div key={name} className="contents">
            <span className="text-muted-foreground">{name}</span>
            <span className="truncate font-mono text-[11.5px] text-text-secondary select-text" title={url}>{url}</span>
          </div>
        ))}
      </div>
    </Field>
  );
}

// ProviderEditor is the dialog a provider's row opens, or Custom provider
// of the Add provider sheet; editing names the provider and the mode
export function ProviderEditor({ editing, all, ...rest }: { editing: { p: EditorProvider; mode?: Props["mode"] } | null; all: Provider[] } & Omit<Props, "p" | "mode" | "all">) {
  return (
    <MotionRoot open={!!editing} onOpenChange={(o) => !o && rest.onClose()}>
      {editing && <Editor key={`${editing.p.id}:${editing.mode ?? "edit"}`} p={editing.p} mode={editing.mode} all={all} {...rest} />}
    </MotionRoot>
  );
}
