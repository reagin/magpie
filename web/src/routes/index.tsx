import { createBrowserRouter, Navigate } from "react-router";
import { AppLayout } from "@/layouts/app";
import { GroupsPage } from "@/pages/groups";
import { KeysPage } from "@/pages/keys";
import { LoginPage } from "@/pages/login.page";
import { MaskingPage } from "@/pages/masking";
import { ProvidersPage } from "@/pages/providers";
import { SettingsPage } from "@/pages/settings";
import { ToolsPage } from "@/pages/tools";
import { UsagePage } from "@/pages/usage";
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
            { path: "/providers", element: <ProvidersPage /> },
            { path: "/groups", element: <GroupsPage /> },
            { path: "/keys", element: <KeysPage /> },
            { path: "/usage", element: <UsagePage /> },
            { path: "/masking", element: <MaskingPage /> },
            { path: "/tools", element: <ToolsPage /> },
            { path: "/settings", element: <SettingsPage /> },
            { path: "*", element: <Navigate to="/providers" replace /> },
          ],
        },
      ],
    },
  ],
  { basename: "/admin" },
);
