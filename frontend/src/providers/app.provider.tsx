import type { ReactNode } from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { TitleTips } from "@/components/title-tips";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { queryClient } from "@/lib/query-client";
import { AppearanceProvider } from "./appearance";

export function AppProvider({ children }: { children: ReactNode }) {
  return (
    <QueryClientProvider client={queryClient}>
      <AppearanceProvider>
        <TooltipProvider delayDuration={400}>
          {children}
          <TitleTips />
          <Toaster position="bottom-right" offset={{ bottom: 60 }} />
        </TooltipProvider>
      </AppearanceProvider>
    </QueryClientProvider>
  );
}
