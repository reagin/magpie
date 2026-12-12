// The ways a provider spreads its requests over its keys or accounts: the
// id provider/save takes, its name and what it does, as the provider
// editor offers them and the Routing page's stage says them.
export const routings: { id: string; name: string; note: string }[] = [
  { id: "", name: "额度优先", note: "不是负载均衡：所有请求（新会话也一样）都给额度最先重置的那一个账号（它剩下的额度到时就作废），直到它快用完或无法响应才换下一个；密钥按顺序。要平均分摊，请选“轮流”或“用量少的优先”。欠费的暂停半小时，额度用完的暂停到重置，被限流的按厂商要求暂停，出错的暂停一分钟，再出错则逐次延长。" },
  { id: "order", name: "按顺序", note: "请求先发给第一个；它额度用完、被限流或出错时，由下一个接手。" },
  { id: "drain", name: "用完再换", note: "请求一直发给同一个，直到它的额度用完，再换列表里的下一个并留在那里：前面的额度恢复了也不会切回去。被限流或出错的那个只在休息期间跳过，之后请求仍回到它。" },
  { id: "pace-drain", name: "到期前逐个用完", note: "请求发给剩余额度 ÷ 距作废小时数最高的订阅，选法同“到期前用完”，然后一直用它，直到用完或出错；再按同样的方法选下一个。" },
  { id: "rotate", name: "轮流", note: "你每发一条消息，就按列表顺序交给下一个；Agent 为这条消息做的工具调用留在同一个上。每换一次会损失部分提示词缓存；会话保持选「整个会话」时，改为整个会话固定在一个上。" },
  { id: "usage", name: "用量少的优先", note: "每个请求发给用量最少的：订阅看已用额度比例，密钥看最近几小时经它的 token 数。" },
  { id: "pace", name: "到期前用完", note: "每个请求发给剩余额度 ÷ 距作废小时数最高的订阅——周额度在重置时作废，更早过期的积分按过期时间算，且不超过 5 小时额度在其重置前还能用的量；5 小时额度用到 90% 以上的，等其他都无法响应时才用，周额度用到 90% 的仍会在重置前用掉。密钥按最近几小时处理的 token 数排序。" },
  { id: "weight", name: "按权重", note: "请求按每个密钥或账号旁设置的权重分配：权重 3 的每接 3 个请求，权重 1 的接 1 个，几个请求之内就均匀分开。出错的在休息期间被跳过，由其他的按各自权重分担；会话按「会话保持」的设置留在原处。" },
  { id: "free", name: "免费优先", note: "先把不花钱的用完：供应商对本订阅的额度或积分不收费的模型排在前面，按它们原来的顺序；这些都不能响应时，才用要花额度的。不花额度的一个都不剩下。" },
  { id: "fast", name: "速度优先", note: "请求先发给最近回答这个模型最快的那个，按首字时间和输出速度算；相差不到一成的保持列出的顺序。最近没测过的每五个请求分到一个，好重新测一次；失败的在休息期间会被跳过。" },
];

// The ways a routing group spreads its requests: a provider's, over all
// its members' keys and accounts (By weight wants the weights the editor
// doesn't set), In order reading member by member, then those only a
// group has.
export const groupRoutings: { id: string; name: string; note: string }[] = [
  ...routings
    .filter((r) => r.id !== "weight")
    .map((r) => (r.id === "order" ? { ...r, note: "按顺序：逐个成员，先用组内第一个模型，无法响应再换下一个；各成员按其供应商的路由在自己的账号或 Key 间分配。" } : r)),
  { id: "cheap", name: "最便宜优先", note: "请求先发给此刻模型最便宜的成员：看此时每百万输入、输出 token 的价格；价格相同时看缓存读取哪个便宜，再相同的按列出的顺序，不知道价格的排最后。" },
  { id: "expiring", name: "免费额度先到期先用", note: "免费套餐的账号，或模型在那里不花钱的，先用，其中免费额度最先失效的最先；用完了就换下一个。只有所有免费的都没有额度了，才用付费的，付费的按额度优先的顺序。" },
  { id: "free-cheap", name: "先免费，再最便宜", note: "免费套餐的账号，或模型在那里不花钱的，先用，其中免费额度最先失效的最先。所有免费的都没有额度了，再用此刻模型最便宜的成员；价格相同的，额度最先重置或过期的先用。不知道价格的排在有价格的后面。" },
  { id: "fit", name: "小上下文优先", note: "每个请求交给能装下它、上下文窗口最小的成员，大窗口的留给长请求；窗口比请求短的不参与。" },
];

// routingName is a routing's one name, a provider's or a group's
export function routingName(id: string | undefined): string {
  const r = id ?? "";
  if (r === "manual") return "手动";
  return groupRoutings.find((x) => x.id === r)?.name ?? routings.find((x) => x.id === r)?.name ?? r;
}
