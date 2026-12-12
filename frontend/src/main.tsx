import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { RouterProvider } from "react-router";
import { trackPresses } from "@/components/dialog-motion";
import { AppProvider } from "@/providers/app.provider";
import { router } from "@/routes";
import "@/styles/globals.css";

// a dialog grows out of what was pressed to open it
trackPresses();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <AppProvider>
      <RouterProvider router={router} />
    </AppProvider>
  </StrictMode>,
);
