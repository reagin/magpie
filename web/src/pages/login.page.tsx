import { useState, type FormEvent } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Navigate, useLocation } from "react-router";
import { ApiError } from "@/api/client";
import { getSession, signIn } from "@/api/session.api";
import { MagpieLogo } from "@/components/magpie-logo";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { queryClient, sessionKey } from "@/lib/query-client";

function reason(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status === 401) return "账号或密码不正确";
    if (e.status === 429) return "失败次数过多，请稍后再试";
    return e.message;
  }
  return "无法连接 magpie";
}

export function LoginPage() {
  const location = useLocation();
  const from = (location.state as { from?: string } | null)?.from ?? "/providers";
  const session = useQuery({ queryKey: sessionKey, queryFn: getSession, staleTime: Infinity });
  const [user, setUser] = useState("");
  const [password, setPassword] = useState("");
  const [missing, setMissing] = useState(false);
  const login = useMutation({
    mutationFn: () => signIn(user.trim(), password),
    onSuccess: (s) => queryClient.setQueryData(sessionKey, s),
  });
  if (session.data) return <Navigate to={from} replace />;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    setMissing(!user.trim() || !password);
    if (login.isPending || !user.trim() || !password) return;
    login.mutate();
  };
  return (
    <div className="flex h-full items-center justify-center overflow-y-auto p-4">
      <form onSubmit={submit} className="w-full max-w-[360px] rounded-xl border bg-card p-8">
        <div className="mb-6 flex flex-col items-center gap-2">
          <MagpieLogo className="size-9" />
          <h1 className="text-2xl font-semibold">magpie</h1>
        </div>
        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="user">账号</Label>
            <Input id="user" className="h-10" autoComplete="username" autoFocus value={user} onChange={(e) => setUser(e.target.value)} aria-invalid={login.isError || undefined} />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="password">密码</Label>
            <Input id="password" className="h-10" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} aria-invalid={login.isError || undefined} />
          </div>
          <p className="h-4 truncate text-xs text-destructive" role="alert">{missing ? "请填写账号和密码" : login.isError ? reason(login.error) : ""}</p>
          <Button type="submit" className="h-10 w-full">
            登录
          </Button>
        </div>
      </form>
    </div>
  );
}
