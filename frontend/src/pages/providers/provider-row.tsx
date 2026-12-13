import type { Provider } from "@/api/providers.api";
import type { Allowance, Slice } from "@/api/usage.api";
import { ListRow, MaskedKey } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import type { Handle } from "@/components/sortable-list";
import { StatusMark } from "@/components/status-mark";
import { Switch } from "@/components/ui/switch";
import { ProviderFacts, ProviderTags, SubLine } from "./provider-facts";

type Props = {
  provider: Provider;
  handle?: Handle;
  onOpen: () => void;
  onToggle: (on: boolean) => void;
  // what it served today, and the allowances its accounts report
  today?: Slice;
  allowances: Allowance[];
};

// ProviderRow is a provider's row: its name with how it bills, where it
// sends and what it served today, then its allowance or budget meters,
// what is wrong with it, today's cost and requests, its key, state and
// switch; a click opens its editor.
export function ProviderRow({ provider: p, handle, onOpen, onToggle, today, allowances }: Props) {
  const icon = <ProviderIcon name={p.icon} className="size-[22px]" />;
  const user = p.account?.logins?.find((l) => l.active)?.user;
  return (
    <div>
      <ListRow
        icon={handle ? handle(icon) : icon}
        name={p.name || p.id}
        nameAside={<ProviderTags p={p} />}
        sub={<SubLine p={p} today={today} />}
        onOpen={onOpen}
        end={
          <>
            <ProviderFacts p={p} today={today} allowances={allowances} />
            {/* the mask is the first to go on a phone's row, before the
                name's line under it */}
            <span className="flex w-[5.5rem] justify-end max-sm:hidden">{p.key.set && !user && <MaskedKey masked={p.key.masked} mark={false} />}</span>
            {/* every row's state in one 12px slot against its switch: one
                size, one column, whatever comes before it */}
            <span className="grid size-3 shrink-0 place-items-center">
              <StatusMark status={p.off ? "off" : p.ready ? "ok" : "fail"} />
            </span>
            <Switch checked={!p.off} onCheckedChange={onToggle} aria-label={`使用 ${p.name}`} />
          </>
        }
      />
    </div>
  );
}
