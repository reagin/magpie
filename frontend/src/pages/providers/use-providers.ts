import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { getProviders, providersKey, type ProvidersState } from "@/api/providers.api";

export function useProviders() {
  return useQuery({ queryKey: providersKey, queryFn: ({ signal }) => getProviders(signal), refetchInterval: 15_000 });
}

// useProviderChange runs a change whose answer is the providers as they
// now are, and says what failed in a toast titled by the action.
export function useProviderChange<A, R extends ProvidersState = ProvidersState>(title: string, fn: (a: A) => Promise<R>) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: (st) => {
      qc.setQueryData(providersKey, st);
      // a signed-out account is gone from magpie either way, as the list
      // shows; its sign-in may still hold at the vendor
      if (st.signedOut?.state === "failed") toast.warning("吊销官方登录失败", { description: st.signedOut.reason });
    },
    onError: (e) => toast.error(title, { description: e.message }),
  });
}
