import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiError } from "@/api/client";
import { addClaudeToken, cancelSignIn, getSettledProviders, getSignIn, providersKey, startSignIn, type SignIn } from "@/api/providers.api";
import { providerOf, remotePage, type Sub } from "./subscriptions";

// Signing is where a subscription's sign-in stands: a question asked before
// anything starts (where, token), then the server's sign-in (st)
export type Signing = {
  sub: Sub;
  step: "where" | "token" | "starting" | "installing" | "waiting" | "settling" | "failed";
  // the way in (ChatGPT's "device" or "browser"), kept for Try again
  site?: string;
  // kept to its link, for a browser on another computer
  linkAsked?: boolean;
  // the account signed in to again
  user?: string;
  st?: SignIn;
  // the browser refused to open the page
  blocked?: boolean;
  error?: string;
};

export type BeginOptions = { where?: boolean; site?: string; linkAsked?: boolean; user?: string };

const gone = "magpie 已不再等待这次登录：magpie 重启过，或这个订阅又开始了另一次登录。请重试。";

// openPage opens a sign-in's page in a new tab; false when the browser blocked it
function openPage(url: string) {
  let w: Window | null = null;
  try {
    w = window.open(url, "_blank");
  } catch {
    /* blocked */
  }
  if (!w) return false;
  try {
    w.opener = null;
  } catch {
    /* another origin already */
  }
  return true;
}

// useSignIn follows one subscription's sign-in at a time: starting another,
// Cancel, or leaving the view gives up the one waiting.
export function useSignIn(onSignedIn: (id?: string) => void) {
  const qc = useQueryClient();
  const [signing, setSigning] = useState<Signing | null>(null);
  // the server's sign-in still waiting, and a count that tells a stale answer
  const waiting = useRef<string | undefined>(undefined);
  const seq = useRef(0);

  const drop = () => {
    seq.current++;
    if (waiting.current) cancelSignIn(waiting.current).catch(() => {});
    waiting.current = undefined;
  };
  // nothing waits when this mounts, so React's development remount cancels nothing
  useEffect(() => () => drop(), []);

  const signedIn = async (sub: Sub, st: Pick<SignIn, "user" | "again" | "using">, token = false) => {
    waiting.current = undefined;
    setSigning({ sub, step: "settling", st: st as SignIn });
    // with the new account's models (the server's ?wait)
    const fresh = await getSettledProviders().catch(() => null);
    if (fresh) qc.setQueryData(providersKey, fresh);
    else await qc.invalidateQueries({ queryKey: providersKey });
    setSigning(null);
    const p = fresh ? providerOf(fresh.providers, sub.agent) : undefined;
    const who = st.user || sub.name;
    if (fresh && !p) toast.error(`${who} 已登录，但 magpie 无法列出它，请反馈此问题`);
    else if (st.again) toast.success(`${who}：该账号已在列表中，已更新登录`);
    else if (token) toast.success(`已添加 ${who}；经 magpie 的请求会和你的其他账号一起使用它`);
    else toast.success(st.using ? `已登录 ${who}` : `已添加 ${who}，随时可以切换`);
    onSignedIn(p?.id);
  };

  const begin = async (sub: Sub, o: BeginOptions = {}) => {
    drop();
    const mine = seq.current;
    // every subscription asks where first, a page opened from another
    // computer than magpie's too: this computer is the browser the page is
    // in, and each one's link, code or pasted address finishes it from yet
    // another device's browser. The account signed in to again (Sign in
    // again) is kept through the question
    if (o.where && !o.site) return setSigning({ sub, step: "where", user: o.user });
    // a page on another computer can't take ChatGPT's browser sign-in back: a code instead
    const site = o.site ?? (sub.agent === "codex" && remotePage ? "device" : undefined);
    const keep = { sub, site, linkAsked: o.linkAsked, user: o.user };
    setSigning({ ...keep, step: "starting" });
    try {
      const st = await startSignIn(sub.agent, { site, user: o.user });
      if (seq.current !== mine) return void cancelSignIn(st.id).catch(() => {});
      waiting.current = st.id;
      const blocked = st.state === "waiting" && !!st.url && !o.linkAsked && !st.opened && !openPage(st.url);
      setSigning({ ...keep, step: st.state === "installing" ? "installing" : "waiting", st, blocked });
    } catch (e) {
      if (seq.current === mine) setSigning({ ...keep, step: "failed", error: (e as Error).message });
    }
  };

  // follow the server's sign-in while it waits
  const id = signing?.st?.id;
  const live = signing?.step === "waiting" || signing?.step === "installing";
  const now = useRef(signing);
  now.current = signing;
  useEffect(() => {
    if (!id || !live) return;
    let stop = false;
    (async () => {
      while (!stop) {
        await new Promise((r) => setTimeout(r, 1000));
        if (stop) return;
        let st: SignIn;
        try {
          st = await getSignIn(id);
        } catch (e) {
          // magpie has no such sign-in any more: asking again would spin forever
          if (e instanceof ApiError && e.status === 404 && !stop) {
            waiting.current = undefined;
            setSigning((cur) => (cur?.st?.id === id ? { ...cur, step: "failed", error: gone } : cur));
            return;
          }
          continue;
        }
        const cur = now.current;
        if (stop || cur?.st?.id !== id) return;
        if (st.state === "done") return void signedIn(cur.sub, st);
        if (st.state === "canceled") {
          waiting.current = undefined;
          return setSigning(null);
        }
        if (st.state === "failed") {
          waiting.current = undefined;
          return setSigning({ ...cur, step: "failed", st, error: st.error });
        }
        // the CLI it needed is in: now its page can open
        const opens = cur.step === "installing" && st.state === "waiting" && !!st.url && !st.opened && !cur.linkAsked;
        const blocked = opens ? !openPage(st.url) : cur.blocked;
        if (opens || cur.step !== st.state || cur.st?.url !== st.url || cur.st?.code !== st.code) setSigning({ ...cur, step: st.state, st, blocked });
      }
    })();
    return () => {
      stop = true;
    };
  }, [id, live]); // eslint-disable-line react-hooks/exhaustive-deps

  const cancel = () => {
    drop();
    setSigning(null);
  };

  // a Claude account from `claude setup-token`; the error stays in the box
  const addToken = async (token: string) => {
    const sub = now.current?.sub;
    if (!sub) return;
    const mine = seq.current;
    try {
      const r = await addClaudeToken(token);
      if (seq.current === mine) await signedIn(sub, { user: r.user }, true);
    } catch (e) {
      if (seq.current === mine) throw e;
    }
  };

  // a question in place of the sign-in under way, which is given up; the
  // way it went (where its page opens, ChatGPT's site, the account) is
  // kept, so the way back starts it as it was
  const ask = (sub: Sub, step: "token") => {
    const cur = now.current;
    drop();
    setSigning({ sub, step, site: cur?.site, linkAsked: cur?.linkAsked, user: cur?.user });
  };

  return { signing, begin, cancel, ask, addToken };
}

// SignInState is a sign-in in progress and what moves it on, as a form
// that starts it in one place and draws it in another passes it on
export type SignInState = ReturnType<typeof useSignIn>;
