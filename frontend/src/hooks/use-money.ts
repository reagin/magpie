import { useSettings } from "@/hooks/use-settings";
import { formatMoney } from "@/utils/format";

// useMoney writes a cost, which the server keeps in dollars, in the
// currency Settings › Usage picks: dollars, yuan at the rate last read, or
// each provider's own (settings.CostIn). A cost of one provider's calls
// names its provider; a sum of several names none, and is shown in the
// total's currency.
export function useMoney() {
  const s = useSettings().data;
  return (usd: number | undefined, provider?: string): string => {
    let cur = s?.currency || "usd";
    if (cur === "provider") cur = provider ? (s?.fx.yuan?.includes(provider) ? "cny" : "usd") : s?.totalCurrency || "usd";
    const rate = s?.fx.rate ?? 0;
    return cur === "cny" && rate > 0 ? formatMoney((usd ?? 0) * rate, "CNY") : formatMoney(usd, "USD");
  };
}
