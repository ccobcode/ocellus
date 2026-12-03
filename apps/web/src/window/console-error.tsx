import { CircleAlert } from "lucide-react";
import * as React from "react";
import { EmptyState } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { useT } from "@/i18n";

function ConsoleFailure() {
    const t = useT();
    return (
        <main className="flex min-h-dvh items-center justify-center bg-background p-6">
            <EmptyState icon={CircleAlert} tone="error" title={t("console.renderFailed")}>
                <Button onClick={() => window.location.reload()}>{t("console.reload")}</Button>
            </EmptyState>
        </main>
    );
}

export class ConsoleErrorBoundary extends React.Component<{ children: React.ReactNode }, { failed: boolean }> {
    state = { failed: false };
    static getDerivedStateFromError() {
        return { failed: true };
    }
    render() {
        return this.state.failed ? <ConsoleFailure /> : this.props.children;
    }
}
