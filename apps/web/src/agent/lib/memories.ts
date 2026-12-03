import { useFetch } from "@/lib/use-fetch";
import { command } from "@/lib/use-list";

export interface MemoryFile {
    path: string;
    name: string;
    description: string;
    type: string;
    content: string;
    revision: string;
    error?: string;
}
export interface MemoryListing {
    directory: string;
    files: MemoryFile[];
}
const scope = (workspace: number) => (workspace ? `?workspace_id=${workspace}` : "");
export function useMemories(workspace: number) {
    return useFetch<MemoryListing>(`/api/v1/agent/memories${scope(workspace)}`);
}
export function saveMemory(workspace: number, name: string, content: string, revision: string) {
    return memoryCommand<MemoryFile>(`/api/v1/agent/memories/${encodeURIComponent(name)}${scope(workspace)}`, "PUT", {
        content,
        revision,
    });
}
export function deleteMemory(workspace: number, file: MemoryFile) {
    return memoryCommand<null>(`/api/v1/agent/memories/${encodeURIComponent(file.path)}${scope(workspace)}`, "DELETE", {
        revision: file.revision,
    });
}

async function memoryCommand<T>(
    path: string,
    method: "PUT" | "DELETE",
    body: unknown,
): Promise<{ ok: boolean; data: T | null; message: string }> {
    const res = await command<T>(path, method, body);
    return res.ok ? { ok: true, data: res.data, message: "" } : { ok: false, data: null, message: res.message };
}
