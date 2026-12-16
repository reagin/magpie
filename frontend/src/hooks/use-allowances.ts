import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { getAllowances } from "@/api/usage.api";

export const allowancesKey = ["allowances"] as const;

// Opening the Usage or Providers page (open) asks the vendors, at most
// every 30s, as the window's Usage page does; the top bar's refresh, which
// invalidates every query and is the only thing that invalidates this
// one, asks them all again; the minute's refresh reads what was kept. An
// asked read is not called off when the page is left: what it reads is
// kept for the next look. One that fails leaves the next read to ask.
const ASK_GAP = 30_000;
let askedAt = -Infinity;
let askNext = false;

// While the server says a read under way will replace what it gave
// (X-Magpie-Reading), it is asked again every 2s, for up to 30s, so a
// fresh reading shows as soon as it lands rather than at the minute's
// refresh.
const READING_GAP = 2_000;
const READING_MOST = 30_000;
const REFRESH = 60_000;
let readingSince = 0;

// useAllowances is every provider's allowances and balances (getAllowances)
export function useAllowances(open = false) {
  const qc = useQueryClient();
  useState(() => {
    if (open && Date.now() - askedAt >= ASK_GAP) askNext = true;
  });
  return useQuery({
    queryKey: allowancesKey,
    queryFn: async (ctx) => {
      const all = !!qc.getQueryState(allowancesKey)?.isInvalidated;
      const asked = askNext || all;
      askNext = false;
      try {
        // the signal taken only for a read not asked, so React Query calls
        // off only that one
        const { cards, reading } = await getAllowances(asked && { all }, asked ? undefined : ctx.signal);
        if (asked) askedAt = Date.now();
        readingSince = reading ? readingSince || Date.now() : 0;
        return cards;
      } catch (e) {
        if (asked) askNext = true;
        throw e;
      }
    },
    refetchInterval: () => (readingSince && Date.now() - readingSince < READING_MOST ? READING_GAP : REFRESH),
  });
}
