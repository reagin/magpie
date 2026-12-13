// The names of a chart's buckets of time (usage.Summary's bucket: hour,
// day or week), in the reader's zone.

const hour = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
const date = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" });

// bucketTick is a bucket's name under its bar: its hour, or its day
export function bucketTick(time: string, bucket: string): string {
  const t = new Date(time);
  return bucket === "hour" ? String(t.getHours()).padStart(2, "0") : date.format(t);
}

// bucketTitle is a bucket's name in full, over its readout
export function bucketTitle(time: string, bucket: string): string {
  const t = new Date(time);
  if (bucket === "hour") return `${date.format(t)} ${hour.format(t)} 起一小时`;
  if (bucket === "week") return `${date.format(t)} 起一周`;
  return date.format(t);
}
