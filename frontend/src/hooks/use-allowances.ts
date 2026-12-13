import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { getAllowances } from "@/api/usage.api";

export const allowancesKey = ["allowances"] as const;

// Opening the Usage page (open) asks the vendors, at most every 30s, as
// the window's Usage page does; the top bar's refresh, which invalidates
// every query and is the only thing that invalidates this one, asks them
// all again; the minute's refresh reads what was kept. An asked read is
// not called off when the page is left: what it reads is kept for the
// next look. One that fails leaves the next read to ask.
const ASK_GAP = 30_000;
let askedAt = -Infinity;
let askNext = false;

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
        const list = await getAllowances(asked && { all }, asked ? undefined : ctx.signal);
        if (asked) askedAt = Date.now();
        return list;
      } catch (e) {
        if (asked) askNext = true;
        throw e;
      }
    },
    refetchInterval: 60_000,
  });
}
