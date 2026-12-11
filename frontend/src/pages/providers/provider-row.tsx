import type { Provider } from "@/api/providers.api";
import { ListRow, MaskedKey } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import type { Handle } from "@/components/sortable-list";
import { StatusMark } from "@/components/status-mark";
import { Switch } from "@/components/ui/switch";

// the row's second line: where its requests go and how many models it
// gives the agents, as magpie's own rows say it
function sub(p: Provider): string {
  const user = p.account?.logins?.find((l) => l.active)?.user;
  const where = user ?? p.host;
  if (p.off) return `${where} · 已关闭`;
  if (!p.ready) return `${where} · ${p.account ? "未登录" : "缺少密钥"}`;
  // one that only draws offers its image models, apart from the chat ones
  const draws = p.drawIds?.length ?? 0;
  return `${where} · ${p.exposed ? `${p.exposed} 个模型` : draws ? `${draws} 个图像模型` : "未暴露模型"}`;
}

type Props = {
  provider: Provider;
  handle?: Handle;
  onOpen: () => void;
  onToggle: (on: boolean) => void;
};

// ProviderRow is a provider's row; a click opens its editor.
export function ProviderRow({ provider: p, handle, onOpen, onToggle }: Props) {
  const icon = <ProviderIcon name={p.icon} className="size-[22px]" />;
  const user = p.account?.logins?.find((l) => l.active)?.user;
  return (
    <div>
      <ListRow
        icon={handle ? handle(icon) : icon}
        name={p.name || p.id}
        sub={sub(p)}
        onOpen={onOpen}
        end={
          <>
            {p.key.set && !user && <MaskedKey masked={p.key.masked} mark={false} />}
            {/* every row's state in one 12px slot against its switch: one
                size, one column, whatever comes before it */}
            <span className="grid size-3 shrink-0 place-items-center">
              <StatusMark status={p.off ? "off" : p.ready ? "ok" : "fail"} />
            </span>
            <Switch checked={!p.off} onCheckedChange={onToggle} aria-label={`使用 ${p.name}`} title={p.off ? "已关闭" : "已开启 · 关闭后不再向 Agent 提供其模型，密钥和设置保留"} />
          </>
        }
      />
    </div>
  );
}
