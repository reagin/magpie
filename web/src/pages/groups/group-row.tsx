import { Fragment } from "react";
import { routings, type Group } from "@/api/groups.api";
import { ListRow, Tag } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import type { Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";

// the members in the order they are tried, as magpie's rows chain them:
// the provider, then the model
function Chain({ g }: { g: Group }) {
  if (!g.members.length) return <>没有成员</>;
  return (
    <>
      {g.memberInfo.map((m, i) => (
        <Fragment key={m.id}>
          {i > 0 && <span className="text-text-faint"> → </span>}
          <span className={m.ready ? "" : "line-through decoration-text-faint"}>
            <span>{m.name || m.provider} </span>
            <span className="text-text-secondary">{m.model || m.id}</span>
          </span>
        </Fragment>
      ))}
    </>
  );
}

export function GroupRow({ group: g, handle, onEdit, onToggle }: { group: Group; handle?: Handle; onEdit: () => void; onToggle: (on: boolean) => void }) {
  const routing = routings.find((r) => r.value === (g.routing || "order"))?.label ?? g.routing;
  const icon = <ProviderIcon name={g.memberInfo.find((m) => m.icon)?.icon} className="size-[22px]" />;
  return (
    <ListRow
      icon={handle ? handle(icon) : icon}
      name={<span className="font-semibold">{g.name || g.id}</span>}
      nameAside={<Tag mono>{g.ref}</Tag>}
      sub={<Chain g={g} />}
      end={
        <>
          <Tag className="max-sm:hidden">{routing}</Tag>
          <Button variant="ghost" onClick={onEdit}>编辑</Button>
          <Switch checked={!g.disabled} aria-label={`启用 ${g.name || g.id}`} onCheckedChange={onToggle} />
        </>
      }
    />
  );
}
