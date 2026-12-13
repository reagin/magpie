import { createBrowserRouter, Navigate } from "react-router";
import { AppLayout } from "@/layouts/app";
import { ContextPage } from "@/pages/context";
import { GatewayPage } from "@/pages/gateway";
import { GroupsPage } from "@/pages/groups";
import { KeysPage } from "@/pages/keys";
import { LoginPage } from "@/pages/login.page";
import { MaskingPage } from "@/pages/masking";
import { MCPPage } from "@/pages/mcp";
import { ProvidersPage } from "@/pages/providers";
import { RoutingPage } from "@/pages/routing";
import { SettingsDialog } from "@/pages/settings";
import { UsagePage } from "@/pages/usage";
import { UsageRequestsPage } from "@/pages/usage-requests";
import { RequireSession } from "./require-session";

// The page is served under /admin/ (internal/admin), which serves its
// index.html for every path it routes here.
export const router = createBrowserRouter(
  [
    { path: "/login", element: <LoginPage /> },
    {
      element: <RequireSession />,
      children: [
        {
          element: <AppLayout settings={<SettingsDialog />} />,
          children: [
            { index: true, element: <Navigate to="/providers" replace /> },
            { path: "/providers/:view?", element: <ProvidersPage /> },
            { path: "/routing", element: <RoutingPage /> },
            { path: "/groups", element: <GroupsPage /> },
            { path: "/gateway", element: <GatewayPage /> },
            { path: "/usage", element: <UsagePage /> },
            { path: "/usage/requests", element: <UsageRequestsPage /> },
            { path: "/masking", element: <MaskingPage /> },
            { path: "/context", element: <ContextPage /> },
            { path: "/keys", element: <KeysPage /> },
            { path: "/mcp", element: <MCPPage /> },
            // the addresses the page had before; the settings are a dialog
            // the address opens over a page
            { path: "/settings", element: <Navigate to="/providers?settings=models" replace /> },
            { path: "/settings/models", element: <Navigate to="/providers?settings=models" replace /> },
            { path: "/settings/privacy", element: <Navigate to="/providers?settings=privacy" replace /> },
            { path: "/tools", element: <Navigate to="/providers?settings=models" replace /> },
            { path: "*", element: <Navigate to="/providers" replace /> },
          ],
        },
      ],
    },
  ],
  { basename: "/admin" },
);
