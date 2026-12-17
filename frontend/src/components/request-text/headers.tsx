import type { Call } from "@/api/trace.api";
import { formatMs } from "@/utils/format";

type Block = { title: string; line?: string; rows: [string, string][] };

const rowsOf = (h: Record<string, string[]> | undefined): [string, string][] => Object.entries(h ?? {}).map(([k, v]) => [k, v.join(", ")]);

// the header blocks as the request went: the agent's to magpie and
// magpie's answer, then each try's request on to the vendor, named by
// where it went and how it came back, and the vendor's answer
function blocksOf(c: Call): Block[] {
  const out: Block[] = [];
  if (c.headers?.request) out.push({ title: "Agent → magpie", rows: rowsOf(c.headers.request) });
  if (c.headers?.response) out.push({ title: "magpie → Agent", rows: rowsOf(c.headers.response) });
  const many = (c.headers?.upstream?.length ?? 0) > 1;
  c.headers?.upstream?.forEach((u, i) => {
    const n = many ? `第 ${i + 1} 次尝试 · ` : "";
    const line = [`${u.method} ${u.url}`, u.status ? String(u.status) : "", u.ms ? formatMs(u.ms) : "", u.proto ?? ""].filter(Boolean).join(" · ");
    out.push({ title: `${n}magpie → 供应商`, line, rows: rowsOf(u.request) });
    if (u.response) out.push({ title: `${n}供应商 → magpie`, rows: rowsOf(u.response) });
  });
  return out;
}

// Headers is a request's headers both ways, a block for each leg it went:
// its title and, for a try, the line it was sent to and how it ended,
// over the headers as a name column and a value column
export function Headers({ c }: { c: Call }) {
  return (
    <div className="flex flex-col gap-5 px-5 py-4">
      {blocksOf(c).map((b, i) => (
        <section key={i} className="flex min-w-0 flex-col gap-2" aria-label={b.title}>
          <div className="flex min-w-0 flex-col gap-0.5">
            <span className="text-xs font-semibold">{b.title}</span>
            {b.line && <span className="font-mono text-2xs text-muted-foreground [overflow-wrap:anywhere] select-text">{b.line}</span>}
          </div>
          {/* a name column beside the values; on a phone each name over its value */}
          <dl className="grid grid-cols-[minmax(6rem,12rem)_minmax(0,1fr)] gap-x-4 gap-y-1 font-mono text-xs leading-relaxed select-text max-sm:grid-cols-1 max-sm:gap-y-0">
            {b.rows.map(([k, v]) => (
              <div key={k} className="contents">
                <dt className="truncate text-muted-foreground" title={k}>{k}</dt>
                <dd className="[overflow-wrap:anywhere] max-sm:mb-1.5">{v}</dd>
              </div>
            ))}
          </dl>
        </section>
      ))}
    </div>
  );
}
