import { useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Navigate, useLocation } from "react-router";
import { CircleAlert, Loader2 } from "lucide-react";
import { ApiError } from "@/api/client";
import { getSession, signIn } from "@/api/session.api";
import { MagpieLogo } from "@/components/magpie-logo";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { queryClient, sessionKey } from "@/lib/query-client";
import { cn } from "cn";

function reason(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status === 401) return "账号或密码不正确";
    if (e.status === 429) return "失败次数过多，请稍后再试";
    return e.message;
  }
  return "无法连接 magpie";
}

// the sign-in's fields: a little inset on the card, the card's own colour
// and the accent's edge while typed in
const field =
  "h-10 rounded-lg bg-surface-2 px-3 text-[16px] transition-[background-color,border-color,box-shadow] duration-150 sm:text-sm dark:border-border-strong/60 hover:border-border-strong focus-visible:border-primary focus-visible:bg-card focus-visible:shadow-[inset_0_0_0_1px_var(--primary)] aria-invalid:border-destructive aria-invalid:focus-visible:shadow-[inset_0_0_0_1px_var(--destructive)]";

// FieldLabel is a field's label, with what is wrong with the field, or a
// hint for it, at the row's other end: the row is always there, so the
// form doesn't move when a message comes or goes.
function FieldLabel({ htmlFor, label, id, message, hint }: { htmlFor: string; label: string; id: string; message: string | null; hint?: string | null }) {
  const text = message ?? hint ?? null;
  return (
    <div className="flex h-4 items-center justify-between gap-3">
      <Label htmlFor={htmlFor} className="shrink-0 text-xs font-medium text-text-secondary">{label}</Label>
      <span id={id} role="alert" className={cn("flex min-w-0 items-center gap-1 text-sub", message ? "text-destructive" : "text-warning")}>
        {text && <CircleAlert className="size-3 shrink-0" aria-hidden />}
        <span className="truncate">{text ?? ""}</span>
      </span>
    </div>
  );
}

export function LoginPage() {
  const location = useLocation();
  const from = (location.state as { from?: string } | null)?.from ?? "/providers";
  const session = useQuery({ queryKey: sessionKey, queryFn: getSession, staleTime: Infinity });
  const [user, setUser] = useState("");
  const [password, setPassword] = useState("");
  const [missing, setMissing] = useState<"user" | "password" | null>(null);
  const [caps, setCaps] = useState(false);
  const userRef = useRef<HTMLInputElement>(null);
  const passwordRef = useRef<HTMLInputElement>(null);
  const login = useMutation({
    mutationFn: () => signIn(user.trim(), password),
    onSuccess: (s) => queryClient.setQueryData(sessionKey, s),
    // a wrong password is typed again: the field is ready for it
    onError: (e) => {
      if (e instanceof ApiError && e.status === 401) {
        passwordRef.current?.focus();
        passwordRef.current?.select();
      }
    },
  });
  const wrong = login.isError && login.error instanceof ApiError && login.error.status === 401;

  // the field to type in first: the account, or the password when the
  // browser filled the account in
  useEffect(() => {
    (userRef.current?.value ? passwordRef : userRef).current?.focus();
  }, []);

  if (session.data) return <Navigate to={from} replace />;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (login.isPending) return;
    const empty = !user.trim() ? "user" : !password ? "password" : null;
    setMissing(empty);
    if (empty) {
      (empty === "user" ? userRef : passwordRef).current?.focus();
      return;
    }
    login.mutate();
  };
  // Enter in the account goes on to the password while it is empty, as a
  // native sign-in does, rather than submitting half the form
  const onUserKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Enter" && user.trim() && !password) {
      e.preventDefault();
      passwordRef.current?.focus();
    }
  };
  const onPasswordKey = (e: KeyboardEvent<HTMLInputElement>) => setCaps(e.getModifierState("CapsLock"));

  // each message where it belongs: a field's beside its label, and what
  // concerns the sign-in as a whole (locked out, magpie unreachable) in
  // the line under the title
  const userMessage = missing === "user" ? "请填写账号" : null;
  const passwordMessage = missing === "password" ? "请填写密码" : wrong ? "账号或密码不正确" : null;
  const formMessage = login.isError && !wrong ? reason(login.error) : null;

  return (
    <div className="relative flex h-full items-center justify-center overflow-y-auto bg-background p-4">
      {/* the sign-in's one ornament: a faint glow of the accent behind the card */}
      <div aria-hidden className="pointer-events-none absolute inset-0 bg-[radial-gradient(520px_circle_at_50%_38%,color-mix(in_srgb,var(--primary)_9%,transparent),transparent_70%)]" />
      <form
        onSubmit={submit}
        noValidate
        className="relative w-full max-w-[360px] rounded-xl border border-border/80 bg-card px-8 pt-9 pb-8 shadow-dialog dark:shadow-[inset_0_1px_0_rgba(255,255,255,.06),var(--shadow-popover)]"
      >
        <div className="mb-7 flex flex-col items-center">
          <span className="mb-3.5 flex size-12 items-center justify-center rounded-[13px] bg-surface-2 text-foreground shadow-thumb ring-1 ring-border">
            <MagpieLogo className="size-7" />
          </span>
          <h1 className="text-xl font-semibold tracking-[-.01em]">magpie</h1>
          <p role="alert" className={cn("mt-1 flex h-4 max-w-full items-center gap-1 text-sub", formMessage ? "text-destructive" : "text-muted-foreground")}>
            {formMessage && <CircleAlert className="size-3 shrink-0" aria-hidden />}
            <span className="truncate">{formMessage ?? "登录以管理网关"}</span>
          </p>
        </div>
        <div className="flex flex-col gap-3.5">
          <div className="flex flex-col gap-1.5">
            <FieldLabel htmlFor="user" label="账号" id="user-message" message={userMessage} />
            <Input
              ref={userRef}
              id="user"
              name="username"
              className={field}
              autoComplete="username"
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              enterKeyHint="next"
              value={user}
              onChange={(e) => { setUser(e.target.value); if (missing === "user") setMissing(null); if (login.isError) login.reset(); }}
              onKeyDown={onUserKey}
              aria-invalid={wrong || missing === "user" || undefined}
              aria-describedby="user-message"
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <FieldLabel htmlFor="password" label="密码" id="password-message" message={passwordMessage} hint={caps ? "大写锁定已开启" : null} />
            <Input
              ref={passwordRef}
              id="password"
              name="password"
              type="password"
              className={field}
              autoComplete="current-password"
              enterKeyHint="go"
              value={password}
              onChange={(e) => { setPassword(e.target.value); if (missing === "password") setMissing(null); if (login.isError) login.reset(); }}
              onKeyDown={onPasswordKey}
              onKeyUp={onPasswordKey}
              onBlur={() => setCaps(false)}
              aria-invalid={wrong || missing === "password" || undefined}
              aria-describedby="password-message"
            />
          </div>
        </div>
        <Button
          type="submit"
          className="mt-6 h-10 w-full rounded-lg text-sm font-medium shadow-[0_1px_2px_rgba(20,22,30,.18)] focus-visible:shadow-[inset_0_0_0_2px_color-mix(in_srgb,var(--primary-foreground)_55%,transparent)] active:translate-y-px"
          aria-busy={login.isPending}
        >
          {login.isPending ? <><Loader2 className="size-4 animate-spin" />正在登录</> : "登录"}
        </Button>
      </form>
    </div>
  );
}
