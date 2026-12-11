import type { Provider, ProvidersState } from "@/api/providers.api";

// Sub is a subscription magpie signs in to itself (provider.StartSignInWith):
// the account comes from the vendor's own sign-in, no key.
export type Sub = {
  agent: string;
  name: string;
  icon: string;
  plans: string;
  hint?: string;
  // one account at a time
  single?: boolean;
};

// the built-in subscriptions, in the order the original lists them; the
// gateway offers one ChatGPT, Codex's, and not ChatGPT API beside it
export const subscriptions: Sub[] = [
  { agent: "claude", name: "Claude", icon: "claude-color", plans: "Pro · Max · Team" },
  { agent: "codex", name: "ChatGPT", icon: "openai", plans: "Plus · Pro · Business" },
  { agent: "cursor", name: "Cursor", icon: "cursor", plans: "Pro · Ultra · Teams", single: true },
  { agent: "grok", name: "Grok", icon: "xai", plans: "SuperGrok · X Premium+" },
  { agent: "copilot", name: "Copilot", icon: "githubcopilot", plans: "Free · Education · Pro · Pro+ · Max · Business · Enterprise" },
  { agent: "zcode", name: "ZCode (GLM Coding Plan)", icon: "zcode", plans: "Lite · Pro · Max · Team" },
  { agent: "workbuddy", name: "WorkBuddy (CodeBuddy)", icon: "workbuddy-color", plans: "Free · Pro" },
  { agent: "workbuddy-ai", name: "WorkBuddy 国际版 (WorkBuddy AI)", icon: "workbuddy-color", plans: "Free · Pro" },
  { agent: "commandcode-plan", name: "Command Code", icon: "commandcode", plans: "Go · Pro · GOAT · Max · Ultra" },
  { agent: "qoder", name: "Qoder 国际版 (qoder.com)", icon: "qoder", plans: "Pro", hint: "适用于 qoder.com（国际站）的账号。" },
  { agent: "qoder-cn", name: "Qoder 中国版 (qoder.cn)", icon: "qoder", plans: "Pro", hint: "适用于 qoder.cn 的账号：阿里云账号 / 手机号登录。" },
  { agent: "devin", name: "Devin", icon: "devin", plans: "Pro · Enterprise" },
  { agent: "zed", name: "Zed", icon: "zed", plans: "Pro · Student · Business" },
  { agent: "factory", name: "Factory", icon: "factory", plans: "Pro · Plus · Max" },
  { agent: "mimo-app", name: "Xiaomi MiMo", icon: "mimocode", plans: "Free · Starter · Plus · Pro · Ultra" },
  { agent: "kiro", name: "Kiro", icon: "kiro-color", plans: "Free · Pro · Pro+ · Power" },
  { agent: "gemini", name: "Gemini CLI", icon: "geminicli-color", plans: "Code Assist Standard · Enterprise" },
  { agent: "antigravity", name: "Antigravity", icon: "antigravity-color", plans: "Google AI Pro · Ultra · free" },
];

// the provider a subscription's accounts are in
export const providerOf = (providers: Provider[], agent: string) => providers.find((p) => p.account?.agent === agent);

// accountsOf counts a subscription's signed-in accounts
export const accountsOf = (providers: Provider[], agent: string) => {
  const p = providerOf(providers, agent);
  return p ? p.account?.logins?.length || 1 : 0;
};

// offered: a built-in moved onto a plugin, or one magpie gives nobody new
// (Antigravity), is listed only while it still has an account here
export function offered(st: ProvidersState, sub: Sub) {
  const moved = st.onPlugins?.includes(sub.agent);
  const retired = (st.movable?.includes(sub.agent) && !moved) || st.noNew?.includes(sub.agent);
  return !moved && (!retired || accountsOf(st.providers, sub.agent) > 0);
}

// remotePage: this page is open from another computer than magpie's
export const remotePage = !/^(localhost|127(\.\d+){3}|\[::1\]|::1)$/i.test(window.location.hostname);
