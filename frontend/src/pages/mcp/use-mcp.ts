import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { getMCP, mcpKey, type MCPState } from "@/api/mcp.api";

export function useMCP() {
  return useQuery({ queryKey: mcpKey, queryFn: ({ signal }) => getMCP(signal), refetchInterval: 30_000 });
}

export function useMCPChange<A>(title: string, fn: (a: A) => Promise<MCPState>) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: (st) => qc.setQueryData(mcpKey, st),
    onError: (e) => toast.error(title, { description: e.message }),
  });
}
