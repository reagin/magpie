import type { Provider } from "@/api/providers.api";
import type { Allowance, Slice } from "@/api/usage.api";
import { ListRow, MaskedKey } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import type { Handle } from "@/components/sortable-list";
import { StatusMark } from "@/components/status-mark";
import { Switch } from "@/components/ui/switch";
import { cardOf, issuesOf, ProviderFacts, ProviderTags, showsKey, statusOf, SubLine, windowsOf, type Columns } from "./provider-facts";

type Props = {
  provider: Provider;
  handle?: Handle;
  onOpen: () => void;
  onToggle: (on: boolean) => void;
  // what it served today, and the allowances its accounts report, still
  // being read while allowancesLoading
  today?: Slice;
  allowances: Allowance[];
  allowancesLoading?: boolean;
  // the end columns some row of the list fills (columnsOf)
  cols: Columns;
};

// ProviderRow is a provider's row: its name with its plan or how it
// bills, the account it uses (or where it sends) and the worst of what is
// wrong with it, then its allowance or budget meters, today's requests
// and cost, its key, state and switch; a click opens its editor, where
// the rest of it is.
export function ProviderRow({ provider: p, handle, onOpen, onToggle, today, allowances, allowancesLoading, cols }: Props) {
  const icon = <ProviderIcon name={p.icon} className="size-[22px]" />;
  const card = cardOf(p, allowances);
  const issues = issuesOf(p, card);
  return (
    <div>
      <ListRow
        icon={handle ? handle(icon) : icon}
        name={p.name || p.id}
        nameAside={<ProviderTags p={p} card={card} />}
        sub={<SubLine p={p} issues={issues} />}
        onOpen={onOpen}
        end={
          <>
            <ProviderFacts p={p} today={today} card={card} loading={allowancesLoading} cols={cols} />
            {/* the mask is the first to go on a phone's row, before the
                name's line under it */}
            {cols.key && <span className="flex w-[5.5rem] justify-end max-sm:hidden">{showsKey(p) && <MaskedKey masked={p.key.masked} mark={false} />}</span>}
            {/* every row's state in one 12px slot against its switch: one
                size, one column, whatever comes before it */}
            <span className="grid size-3 shrink-0 place-items-center">
              <StatusMark status={statusOf(p, issues, windowsOf(card))} />
            </span>
            <Switch checked={!p.off} onCheckedChange={onToggle} aria-label={`使用 ${p.name}`} />
          </>
        }
      />
    </div>
  );
}
