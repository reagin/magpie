// what a call was for (usage.PurposeOf): the ledger's purpose ids, by the
// names upstream's catalog gives them; a purpose not listed shows by its
// own kind
const names: Record<string, string> = {
  unmarked: "对话",
  "kind:guardian": "审批判定",
  "kind:review": "审查",
  "kind:group_review": "路由组审查",
  "kind:compact": "压缩",
  "kind:memory_consolidation": "记忆",
  "kind:thread_title": "标题",
  "kind:thread_description": "描述",
  "kind:composer_predictions": "预测",
  "kind:collab_spawn": "子代理",
  "kind:luna_reserve": "Luna 储备",
  "kind:ambient_suggestions": "提示词建议",
  "kind:web_search": "联网搜索",
  "kind:web_fetch": "读取网页",
  "kind:vision": "图片描述",
  "kind:routing": "路由分类器",
  "kind:connection_check": "连接检查",
  "kind:provider_test": "测试",
  "kind:api_detect": "检测协议",
  "kind:model_list": "模型列表",
  "kind:mcp": "MCP 工具",
  "kind:cache_keepalive": "缓存保活",
  "kind:advisor": "顾问",
  "kind:agent_summary": "进度摘要",
  "kind:auto_mode_check": "自动模式检查",
};

export function purposeName(id: string): string {
  return names[id] ?? id.replace(/^kind:/, "");
}
