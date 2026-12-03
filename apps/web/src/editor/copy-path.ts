import { toast } from "sonner";
import type { T } from "@/i18n";

export async function copyPath(t: T, path: string) {
    try {
        await navigator.clipboard.writeText(path);
    } catch (err) {
        toast.error(t("files.copyFailed"), { description: err instanceof Error ? err.message : String(err) });
    }
}
