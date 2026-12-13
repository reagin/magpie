// What each page's counts count, where pages count alike things apart:
// the routing page counts every request through the gateway, the Usage
// and Requests pages the calls sent on to a provider, and the context
// page its own sessions beside those the agents name.
export const callsHint = "发给供应商的调用。网关自己拒绝、没有发出的请求不计入，只列在请求页的表格里";
export const routedHint = "经过网关的请求，也包括没有发给供应商就结束的";
export const namedSessionsHint = "Agent 在请求里写明的会话。上下文页另把没有写明、开头相同的对话也算作会话";
export const ctxSessionsHint = "Agent 写明的会话，以及没有写明、开头相同的对话";
