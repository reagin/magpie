// runEach runs fn for each id in turn, one after another so that writes to
// one file don't race, and gives those that failed, each with why.
export async function runEach(ids: string[], fn: (id: string) => Promise<unknown>) {
  const failed: { id: string; error: string }[] = [];
  for (const id of ids) {
    try {
      await fn(id);
    } catch (e) {
      failed.push({ id, error: e instanceof Error ? e.message : String(e) });
    }
  }
  return failed;
}
