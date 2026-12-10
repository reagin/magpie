import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { getGroups, groupsKey, type GroupsState } from "@/api/groups.api";

export function useGroups() {
  return useQuery({ queryKey: groupsKey, queryFn: ({ signal }) => getGroups(signal), refetchInterval: 15_000 });
}

export function useGroupChange<A>(title: string, fn: (a: A) => Promise<GroupsState>) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: (st) => qc.setQueryData(groupsKey, st),
    onError: (e) => toast.error(title, { description: e.message }),
  });
}
