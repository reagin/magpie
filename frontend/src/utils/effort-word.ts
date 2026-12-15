// effortWord names a reasoning level (catalog.EffortRank) as the page
// says it, or the level itself when it has no name here
const effortWords: Record<string, string> = { none: "不思考", minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "很高", max: "最高", persistent: "持续" };

export const effortWord = (l: string) => effortWords[l] ?? l;
