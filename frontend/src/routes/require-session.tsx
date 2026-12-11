import { useQuery } from "@tanstack/react-query";
import { Navigate, Outlet, useLocation } from "react-router";
import { getSession } from "@/api/session.api";
import { RegionError, RegionLoading } from "@/components/region-state";
import { sessionKey } from "@/lib/query-client";

// RequireSession shows its routes to a signed-in session, and the sign-in
// to anyone else, coming back to where they were after it.
export function RequireSession() {
  const session = useQuery({ queryKey: sessionKey, queryFn: getSession, staleTime: Infinity });
  const location = useLocation();
  if (session.isPending) return <RegionLoading className="h-full" />;
  if (session.isError) return <RegionError className="h-full" title="无法连接 magpie" error={session.error} />;
  if (!session.data) return <Navigate to="/login" replace state={{ from: location.pathname + location.search }} />;
  return <Outlet />;
}
