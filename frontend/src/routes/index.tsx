import { createBrowserRouter, Navigate } from "react-router";
import { AppLayout } from "@/layouts/app";
import { GatewayPage } from "@/pages/gateway";
import { GroupsPage } from "@/pages/groups";
import { LoginPage } from "@/pages/login.page";
import { MaskingPage } from "@/pages/masking";
import { MCPPage } from "@/pages/mcp";
import { ProvidersPage } from "@/pages/providers";
import { RoutingPage } from "@/pages/routing";
import { SettingsPage } from "@/pages/settings";
import { SettingsModelsPage } from "@/pages/settings-models";
import { SettingsPrivacyPage } from "@/pages/settings-privacy";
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
          element: <AppLayout />,
          children: [
            { index: true, element: <Navigate to="/providers" replace /> },
            { path: "/providers/:view?", element: <ProvidersPage /> },
            { path: "/routing", element: <RoutingPage /> },
            { path: "/groups", element: <GroupsPage /> },
            { path: "/gateway", element: <GatewayPage /> },
            { path: "/usage", element: <UsagePage /> },
            { path: "/usage/requests", element: <UsageRequestsPage /> },
            { path: "/masking", element: <MaskingPage /> },
            { path: "/mcp", element: <MCPPage /> },
            { path: "/settings", element: <SettingsPage /> },
            { path: "/settings/models", element: <SettingsModelsPage /> },
            { path: "/settings/privacy", element: <SettingsPrivacyPage /> },
            // the addresses the page had before
            { path: "/keys", element: <Navigate to="/gateway" replace /> },
            { path: "/tools", element: <Navigate to="/settings/models" replace /> },
            { path: "*", element: <Navigate to="/providers" replace /> },
          ],
        },
      ],
    },
  ],
  { basename: "/admin" },
);
