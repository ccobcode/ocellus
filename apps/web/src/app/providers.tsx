import { attachScrollActivity, TooltipProvider } from "@ocellus/design";
import { QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { startChanges } from "@/lib/changes";
import { queryClient } from "@/lib/use-fetch";

export function Providers({ children }: { children: React.ReactNode }) {
    React.useEffect(() => startChanges(), []);
    React.useEffect(() => attachScrollActivity(), []);

    return (
        <QueryClientProvider client={queryClient}>
            <TooltipProvider delayDuration={200}>{children}</TooltipProvider>
        </QueryClientProvider>
    );
}
