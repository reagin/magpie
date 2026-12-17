// What each page's counts count, where pages count alike things apart:
// the Routing, Usage and Requests pages count every request through the
// gateway; the Providers page and the rankings by provider, account or
// model those sent on to a provider; and the context page its own
// sessions beside those the agents name.
export const routedHint = "经过网关的请求，也包括没有发给供应商就结束的";
export const ctxSessionsHint = "Agent 写明的会话，以及没有写明、开头相同的对话";
