import { QueryCache, QueryClient, MutationCache } from "@tanstack/react-query";
import { ApiError } from "@/api/client";

export const sessionKey = ["session"] as const;

// A 401 anywhere means the session ended (expired, or magpie restarted):
// the page goes back to its sign-in.
function signedOut(error: unknown) {
  if (error instanceof ApiError && error.status === 401) {
    queryClient.setQueryData(sessionKey, null);
  }
}

export const queryClient = new QueryClient({
  queryCache: new QueryCache({ onError: signedOut }),
  mutationCache: new MutationCache({ onError: signedOut }),
  defaultOptions: {
    queries: {
      retry: (count, error) => !(error instanceof ApiError && error.status < 500) && count < 2,
      refetchOnWindowFocus: true,
      staleTime: 5_000,
    },
  },
});
