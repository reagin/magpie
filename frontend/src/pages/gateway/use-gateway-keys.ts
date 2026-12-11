import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { changeGatewayKey, gatewayKeysKey, getGatewayKeys } from "@/api/caller-keys.api";

export function useGatewayKeys() {
  return useQuery({ queryKey: gatewayKeysKey, queryFn: ({ signal }) => getGatewayKeys(signal), refetchInterval: 15_000 });
}

type Args = { action: Parameters<typeof changeGatewayKey>[0]; key?: string; name?: string; index?: number };

export function useGatewayKeyChange(title: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ action, ...change }: Args) => changeGatewayKey(action, change),
    onSuccess: (st) => qc.setQueryData(gatewayKeysKey, { keys: st.keys }),
    onError: (e) => toast.error(title, { description: e.message }),
  });
}
