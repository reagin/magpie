import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, Loader2 } from "lucide-react";
import { toast } from "sonner";
import { cancelMCPSignIn, finishMCPSignIn, getMCPSignIn, mcpKey, type MCPSignIn } from "@/api/mcp.api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

// MCPSignInPanel follows magpie's OAuth sign-in to a server: its page is
// opened in this browser, and the address the browser ends on (which
// points at the server's own computer) is pasted back to finish it.
export function MCPSignInPanel({ start, onDone }: { start: MCPSignIn; onDone: () => void }) {
  const qc = useQueryClient();
  const [pasted, setPasted] = useState("");
  const live = useQuery({
    queryKey: ["mcp-signin", start.id],
    queryFn: () => getMCPSignIn(start.id),
    initialData: start,
    refetchInterval: (q) => (q.state.data?.state === "waiting" ? 1500 : false),
  });
  const st = live.data;
  const finish = useMutation({ mutationFn: () => finishMCPSignIn(start.id, pasted.trim()), onError: (e) => toast.error("提交登录地址失败", { description: e.message }) });
  useEffect(() => {
    if (st.state === "done") {
      qc.invalidateQueries({ queryKey: mcpKey });
      toast.success(`已登录 ${start.server}`);
      onDone();
    }
  }, [st.state, start.server, qc, onDone]);
  useEffect(() => () => { if (live.data?.state === "waiting") cancelMCPSignIn(start.id).catch(() => {}); }, [start.id]); // eslint-disable-line react-hooks/exhaustive-deps

  if (st.state === "failed" || st.state === "canceled") return <p className="text-xs text-destructive select-text">{st.error || "登录已取消"}</p>;
  return (
    <div className="flex flex-col gap-2">
      {st.url && (
        <div>
          <Button asChild variant="outline" size="action">
            <a href={st.url} target="_blank" rel="noreferrer noopener"><ExternalLink />打开登录页</a>
          </Button>
        </div>
      )}
      <form className="flex gap-2" onSubmit={(e) => { e.preventDefault(); if (pasted.trim() && !finish.isPending) finish.mutate(); }}>
        <Input className="font-mono" placeholder="登录后浏览器停在无法打开的地址时，把该地址粘贴到这里" value={pasted} onChange={(e) => setPasted(e.target.value)} autoComplete="off" spellCheck={false} aria-label="登录后的地址" />
        <Button type="submit" variant="outline" size="action">提交</Button>
      </form>
      <p className="flex items-center gap-1.5 text-sub text-muted-foreground"><Loader2 className="size-3 animate-spin" />等待登录完成</p>
    </div>
  );
}
