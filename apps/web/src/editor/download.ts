import { toast } from "sonner";
import type { T } from "@/i18n";
import { downloadWorkspaceFile } from "./api";

export async function downloadFile(t: T, workspaceID: number, path: string) {
    try {
        const blob = await downloadWorkspaceFile(workspaceID, path);
        const a = document.createElement("a");
        a.href = URL.createObjectURL(blob);
        a.download = path.split("/").pop() || path;
        a.click();
        // 延迟回收 object URL, 留出浏览器异步读取下载内容的时间.
        setTimeout(() => URL.revokeObjectURL(a.href), 60_000);
    } catch (err) {
        toast.error(t("files.downloadFailed"), { description: err instanceof Error ? err.message : String(err) });
    }
}
