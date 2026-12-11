import { useRef, useState, type FormEvent, type ReactNode } from "react";
import { Check, Copy, Loader2 } from "lucide-react";
import { finishSignIn } from "@/api/providers.api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "cn";
import type { BeginOptions, Signing } from "./use-sign-in";

function CopyButton({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      aria-label={label}
      title={label}
      onClick={() => navigator.clipboard.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1200); })}
    >
      {done ? <Check className="size-3.5 text-success" /> : <Copy className="size-3.5" />}
    </Button>
  );
}

// a way in other than the one under way, beside Cancel in the title row
function Way({ children, title, onClick }: { children: ReactNode; title?: string; onClick: () => void }) {
  return (
    <Button type="button" variant="ghost" title={title} className="text-text-secondary" onClick={onClick}>
      {children}
    </Button>
  );
}

const Mark = () => <span aria-hidden className="grid size-4 place-items-center rounded-full bg-foreground text-[11px] font-semibold text-card">!</span>;
const Spinner = () => <Loader2 aria-hidden className="size-4 animate-spin text-muted-foreground" />;
const Say = ({ children, className }: { children: ReactNode; className?: string }) => <span className={cn("text-sub text-muted-foreground [overflow-wrap:anywhere]", className)}>{children}</span>;

// Step names one step of a sign-in that takes two; n is left out when it
// takes one. It spans the steps' grid (Steps).
function Step({ n, children }: { n?: number; children: ReactNode }) {
  return (
    <span className="col-span-3 flex items-start gap-1.5 text-xs leading-4 text-text-secondary [overflow-wrap:anywhere] not-first:mt-1.5">
      {n && <span aria-hidden className="grid size-4 shrink-0 place-items-center rounded-full bg-pill text-[11px] font-medium text-foreground">{n}</span>}
      <span className="min-w-0">{children}</span>
    </span>
  );
}

// Steps lays the steps out on one grid, a field, a 28px icon and a button
// wide, so every row's controls share a height and a right edge.
const Steps = ({ children }: { children: ReactNode }) => (
  <div className="mt-2.5 grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-1.5 gap-y-1.5">{children}</div>
);

// PasteForm finishes a sign-in with what the browser ended on: the
// address, the code the page shows, or a key made on the keys page. Its
// field takes the first column; Finish the other two (Steps).
function PasteForm({ s }: { s: Signing }) {
  const st = s.st!;
  const field = useRef<HTMLInputElement>(null);
  const [value, setValue] = useState("");
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState(false);
  const [empty, setEmpty] = useState(false);
  const [why, setWhy] = useState("");
  const what = st.pasteCode ? "验证码" : st.pasteKey ? "API 密钥" : "回调 URL";
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || sent) return;
    if (!value.trim()) {
      setEmpty(true);
      field.current?.focus();
      return;
    }
    setBusy(true);
    setWhy("");
    try {
      await finishSignIn(st.id, value.trim());
      setSent(true);
    } catch (err) {
      setWhy((err as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <form className="contents" onSubmit={submit}>
      <Input
        ref={field}
        className="h-7 font-mono text-xs"
        type={st.pasteKey ? "password" : "text"}
        placeholder={st.pasteCallback && !st.pasteCode && !st.pasteKey ? "http://localhost:…/callback?code=…" : what}
        aria-label={what}
        aria-invalid={empty || undefined}
        value={value}
        onChange={(e) => { setValue(e.target.value); setEmpty(false); setWhy(""); }}
        readOnly={busy || sent}
        autoComplete="off"
        spellCheck={false}
      />
      <Button type="submit" className="col-span-2 h-7 px-3" aria-busy={busy || sent || undefined}>完成登录</Button>
      {why && <Say className="col-span-3 text-destructive select-text">{why}</Say>}
    </form>
  );
}

// TokenForm adds a Claude account by the token `claude setup-token` prints;
// its field and Add sit on the token step's grid (Steps)
function TokenForm({ addToken }: { addToken: (token: string) => Promise<void> }) {
  const field = useRef<HTMLInputElement>(null);
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [empty, setEmpty] = useState(false);
  const [why, setWhy] = useState("");
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    if (!token.trim()) {
      setEmpty(true);
      field.current?.focus();
      return;
    }
    setBusy(true);
    setWhy("");
    try {
      await addToken(token.trim());
    } catch (err) {
      setWhy((err as Error).message);
      setBusy(false);
    }
  };
  return (
    <>
      <form className="contents" onSubmit={submit}>
        <Input
          ref={field}
          className="h-7 font-mono text-xs"
          type="password"
          placeholder="sk-ant-oat01-…"
          aria-label="用 setup-token 添加 Claude 账号"
          aria-invalid={empty || undefined}
          value={token}
          onChange={(e) => { setToken(e.target.value); setEmpty(false); setWhy(""); }}
          readOnly={busy}
          autoFocus
          autoComplete="off"
          spellCheck={false}
        />
        <Button type="submit" className="col-span-2 h-7 px-3" aria-busy={busy || undefined}>添加</Button>
        {why && <Say className="col-span-3 text-destructive select-text">{why}</Say>}
      </form>
    </>
  );
}

// SignInBox is where a subscription's sign-in stands, under the tile that
// started it: a question before anything opens, the browser being waited
// on, or what went wrong. Its title row holds every action, Cancel last;
// what the user does goes below, in steps.
export function SignInBox({ signing: s, begin, cancel, ask, addToken }: {
  signing: Signing;
  begin: (sub: Signing["sub"], o?: BeginOptions) => void;
  cancel: () => void;
  ask: (sub: Signing["sub"], step: "token") => void;
  addToken: (token: string) => Promise<void>;
}) {
  const { sub, st } = s;
  const close = <Button type="button" variant="ghost" title={s.step === "waiting" ? "不再等待这次登录" : undefined} onClick={cancel}>取消</Button>;
  // the way this sign-in goes: the account, where its page opens (here, or
  // as a link for another computer: chosen once, at the start, and kept)
  // and ChatGPT's site. Every switch below changes the site alone; Retry
  // and the way back from setup-token start it as it is.
  const way = { user: s.user, site: s.site, linkAsked: s.linkAsked };
  // ChatGPT: the browser's sign-in, or a code on its device page
  const codexWay = sub.agent === "codex" && (
    s.site === "device"
      ? <Way onClick={() => begin(sub, { ...way, site: "browser" })}>改在浏览器中登录</Way>
      : <Way title="适合 magpie 运行在服务器或 Docker 中时：在 ChatGPT 页面输入验证码，无需复制回调地址" onClick={() => begin(sub, { ...way, site: "device" })}>改用验证码登录</Way>
  );
  const tokenWay = sub.agent === "claude" && <Way onClick={() => ask(sub, "token")}>改用 setup-token…</Way>;
  // every other way in, alike while it waits and once it failed
  const ways = <>{codexWay}{tokenWay}</>;

  // the lead (a spinner or the mark) sits beside the title row, centred
  // on it at any control height; the rest lines up under the title
  const frame = (lead: ReactNode, title: ReactNode, actions: ReactNode, body?: ReactNode) => (
    <div role="status" className={cn("grid items-start gap-x-[11px] rounded-card bg-surface-2 p-3 text-ctl", lead ? "grid-cols-[16px_minmax(0,1fr)]" : "grid-cols-[minmax(0,1fr)]")}>
      {lead && <span className="col-start-1 row-start-1 grid self-center">{lead}</span>}
      <div className={cn("row-start-1 flex min-h-6 flex-wrap items-center justify-end gap-x-1 gap-y-1", lead && "col-start-2")}>
        <span className="mr-auto min-w-0 flex-1 basis-[12em] font-medium text-foreground [overflow-wrap:anywhere]">{title}</span>
        {/* the actions move together: short of room, all of them go under the
            title, and wrap there only when they still don't fit */}
        {actions && <span className="flex max-w-full flex-wrap items-center justify-end gap-0.5">{actions}</span>}
      </div>
      {body && <div className={cn("flex min-w-0 flex-col gap-0.5 leading-[1.35] [&>*:first-child]:mt-0.5", lead && "col-start-2")}>{body}</div>}
    </div>
  );

  if (s.step === "where") {
    return frame(
      null,
      <>登录 {sub.name}</>,
      <>
        {close}
        <Way onClick={() => begin(sub, { user: s.user, linkAsked: true })}>在另一台电脑上登录…</Way>
        <Button type="button" className="px-2.5" onClick={() => begin(sub, { user: s.user })}>在这台电脑上登录</Button>
      </>,
    );
  }

  if (s.step === "token") {
    // the way back: the browser's sign-in, as it went before (ask keeps it)
    return frame(
      null,
      <>用 setup-token 添加 Claude 账号</>,
      <>
        <Way onClick={() => begin(sub, way)}>改在浏览器中登录</Way>
        {close}
      </>,
      <>
        <Say>用 Claude Code 生成的长期 token 添加账号。这样添加的账号以 token 命名，用量要等收到一次回复后才显示。</Say>
        <Steps>
          <Step n={1}>在装有 Claude Code 的电脑上运行这条命令，按提示登录</Step>
          <div className="col-span-3 flex items-center gap-1.5">
            <code className="h-7 rounded-md border bg-card px-[9px] font-mono text-xs leading-[26px] text-text-secondary select-all pointer-coarse:h-11 pointer-coarse:leading-[42px]">claude setup-token</code>
            <CopyButton text="claude setup-token" label="复制命令" />
          </div>
          <Step n={2}>把它输出的 token 粘贴到这里</Step>
          <TokenForm addToken={addToken} />
        </Steps>
      </>,
    );
  }

  if (s.step === "failed") {
    return frame(
      <Mark />,
      <>登录未完成</>,
      <>
        {ways}
        {close}
        <Button type="button" className="px-2.5" onClick={() => begin(sub, way)}>重试</Button>
      </>,
      s.error && <Say className="select-text">{s.error}</Say>,
    );
  }

  if (s.step === "settling") {
    return frame(<Spinner />, <>已登录 {st?.user || sub.name}</>, null, <Say>正在读取账号的模型…</Say>);
  }

  if (s.step === "installing") {
    return frame(
      <Spinner />,
      <>正在安装 {st?.installing}…</>,
      close,
      <Say>{sub.name} 要通过它自己的 CLI 使用，正在把官方 CLI 下载到 magpie 的数据目录，完成后继续登录。</Say>,
    );
  }

  // starting or waiting on the browser
  // asked for its link alone, for a browser on another computer
  const linkOnly = s.linkAsked && !st?.opened;
  const paste = !!st && (st.pasteCallback || st.pasteCode || st.pasteKey);
  // with a field to paste into, the link is the first of two steps
  const two = paste && !!st?.url;
  const say = !st ? "正在开始登录…"
    : st.instructions ? st.instructions
    : s.blocked ? "浏览器拦下了登录页面，没让它打开。请点「打开」，或把链接复制到浏览器里打开。"
    : two ? (linkOnly ? "在另一台电脑的浏览器里完成这两步。" : "完成后账号会出现在这里。")
    : linkOnly ? (st.code ? "在另一台电脑的浏览器里打开下面的页面，输入验证码。" : "把下面的链接复制到另一台电脑的浏览器里打开并登录。")
    : st.pasteCode ? "已打开登录页，请将页面显示的代码粘贴到下方。"
    : st.code && sub.agent === "codex" ? "已打开 ChatGPT 设备登录页，请在其中输入下方验证码；完成后账号会出现在这里。"
    : st.code ? "已打开 GitHub 设备登录页，请在其中输入下方验证码；完成后账号会出现在这里。"
    : "已打开登录页，完成后账号会出现在这里。";
  // what the field takes, said as the second step
  const pasteStep = !st ? null
    : st.pasteKey ? <>页面连不上 magpie（运行在服务器或 Docker 中）时，在 {sub.name} 的密钥页创建 API 密钥，粘贴到这里{st.keysURL && <>：<a href={st.keysURL} target="_blank" rel="noreferrer noopener" className="text-primary hover:underline">打开密钥页面</a></>}</>
    : st.pasteCode ? <>把登录页显示的代码粘贴到这里</>
    : st.callbackBlocked === "reserved" ? <>Windows 为 Hyper-V、WSL 或 Docker 保留了回调端口 {st.callbackPort}，浏览器最终停在的页面打不开：把它的完整地址粘贴到这里</>
    : st.callbackBlocked ? <>回调端口 {st.callbackPort} 被其他程序占用，浏览器最终停在的页面完成不了登录：把它的完整地址粘贴到这里</>
    : <>浏览器停在打不开的页面时，把它的完整地址粘贴到这里</>;
  return frame(
    <Spinner />,
    <>请在浏览器中完成 {sub.name} 登录</>,
    <>
      {st && s.step === "waiting" && ways}
      {close}
    </>,
    <>
      <Say>{say}</Say>
      {st && (st.code || st.url || paste) && (
        <Steps>
          {st.code && (
            <div className="col-span-3 flex items-center gap-1.5">
              <code className="rounded-md border bg-card px-[9px] py-1 font-mono text-[17px] leading-[1.2] font-semibold tracking-[.12em] select-all">{st.code}</code>
              <CopyButton text={st.code} label="复制验证码" />
            </div>
          )}
          {st.url && (
            <>
              {two && <Step n={1}>{linkOnly || s.blocked ? "打开登录页并登录" : "在已打开的登录页里登录"}</Step>}
              <code title="要用其他浏览器或浏览器配置登录，复制此链接到那里打开" className="h-7 min-w-0 cursor-text truncate rounded-md border bg-card px-[9px] font-mono text-[11px] leading-[26px] text-text-secondary select-all pointer-coarse:h-11 pointer-coarse:leading-[42px]">{st.url}</code>
              <CopyButton text={st.url} label="复制链接" />
              <Button asChild variant="outline" className="h-7 px-2.5">
                <a href={st.url} target="_blank" rel="noreferrer noopener">{linkOnly || s.blocked ? "打开" : "重新打开"}</a>
              </Button>
            </>
          )}
          {paste && (
            <>
              <Step n={two ? 2 : undefined}>{pasteStep}</Step>
              <PasteForm key={st.id} s={s} />
            </>
          )}
        </Steps>
      )}
    </>,
  );
}
