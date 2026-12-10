import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, ExternalLink, Loader2 } from "lucide-react";
import { toast } from "sonner";
import { cancelSignIn, finishSignIn, getSignIn, providersKey, type SignIn } from "@/api/providers.api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

function CopyText({ text }: { text: string }) {
  const [done, setDone] = useState(false);
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label="复制"
      onClick={() => navigator.clipboard.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1200); })}
    >
      {done ? <Check className="size-4 text-success" /> : <Copy className="size-4" />}
    </Button>
  );
}

// SignInPanel follows a subscription's sign-in: the vendor's page opened in
// this browser, its code to type there, or the address it ends on pasted
// back, until magpie has the account.
export function SignInPanel({ start, onDone }: { start: SignIn; onDone: () => void }) {
  const qc = useQueryClient();
  const [pasted, setPasted] = useState("");
  const live = useQuery({
    queryKey: ["signin", start.id],
    queryFn: () => getSignIn(start.id),
    initialData: start,
    refetchInterval: (q) => (q.state.data && ["waiting", "installing"].includes(q.state.data.state) ? 1500 : false),
  });
  const st = live.data;
  const finish = useMutation({ mutationFn: () => finishSignIn(start.id, pasted.trim()), onError: (e) => toast.error("提交登录地址失败", { description: e.message }) });

  useEffect(() => {
    if (st.state === "done") {
      qc.invalidateQueries({ queryKey: providersKey });
      toast.success("账号已登录", { description: st.user });
      onDone();
    }
  }, [st.state, st.user, qc, onDone]);
  // a sign-in left open is cancelled with the dialog
  useEffect(() => () => { if (["waiting", "installing"].includes(live.data?.state ?? "")) cancelSignIn(start.id).catch(() => {}); }, [start.id]); // eslint-disable-line react-hooks/exhaustive-deps

  if (st.state === "failed" || st.state === "canceled") {
    return <p className="text-sm text-destructive select-text">{st.error || "登录已取消"}</p>;
  }
  if (st.state === "installing") {
    return (
      <p className="flex items-center gap-2 text-sm text-muted-foreground">
        <Loader2 className="size-4 animate-spin" />正在安装 {st.installing}
      </p>
    );
  }
  return (
    <div className="flex flex-col gap-4">
      {st.instructions && <p className="text-sm text-text-secondary select-text">{st.instructions}</p>}
      {st.url && (
        <div className="flex items-center gap-2">
          <Button asChild>
            <a href={st.url} target="_blank" rel="noreferrer noopener"><ExternalLink className="size-4" />打开登录页</a>
          </Button>
          <CopyText text={st.url} />
          <span className="text-xs text-muted-foreground">在此浏览器中完成登录</span>
        </div>
      )}
      {st.code && (
        <div className="flex items-center gap-2">
          <span className="text-xs text-muted-foreground">登录页上输入</span>
          <code className="rounded-md bg-surface-2 px-2 py-1 font-mono text-lg tracking-widest select-all">{st.code}</code>
          <CopyText text={st.code} />
        </div>
      )}
      {(st.pasteCallback || st.pasteCode) && (
        <form className="flex flex-col gap-1.5" onSubmit={(e) => { e.preventDefault(); if (pasted.trim() && !finish.isPending) finish.mutate(); }}>
          <label htmlFor="signin-paste" className="text-xs text-muted-foreground">
            {st.pasteCode ? "粘贴登录页给出的授权码" : "登录后浏览器停在无法打开的地址时，把该地址粘贴到这里"}
          </label>
          <div className="flex gap-2">
            <Input id="signin-paste" className="font-mono" value={pasted} onChange={(e) => setPasted(e.target.value)} autoComplete="off" spellCheck={false} />
            <Button type="submit" variant="outline" size="action">提交</Button>
          </div>
        </form>
      )}
      <p className="flex items-center gap-2 text-xs text-muted-foreground">
        <Loader2 className="size-3.5 animate-spin" />等待登录完成
      </p>
    </div>
  );
}
