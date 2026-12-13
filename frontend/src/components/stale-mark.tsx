import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatDateTime } from "@/utils/format";

type Read = { isError: boolean; data: unknown; error: unknown; dataUpdatedAt: number };

// StaleMark says a region still shows its last data because reading it
// again failed: the page keeps what it had rather than trading it for the
// error, and the mark tells when that was and why the read failed. It
// shows nothing while the data is fresh.
export function StaleMark({ read }: { read: Read }) {
  if (!read.isError || read.data === undefined) return null;
  const why = read.error instanceof Error ? read.error.message : String(read.error);
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className="flex shrink-0 cursor-default items-center gap-1.5 text-xs text-warning" role="status">
          <i aria-hidden className="size-1.5 rounded-full bg-warning" />
          未更新
        </span>
      </TooltipTrigger>
      <TooltipContent className="max-w-72">
        读取失败，显示的是 {formatDateTime(read.dataUpdatedAt)} 的数据：{why}
      </TooltipContent>
    </Tooltip>
  );
}
