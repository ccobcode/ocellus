import { apiFetch } from "@/lib/api";
import type { Envelope, User } from "@/lib/types";

export type Session =
    { state: "authenticated"; user: User } | { state: "unauthenticated" } | { state: "unavailable"; message: string };

export const auth = {
    async session(): Promise<Session> {
        let res: Response;
        try {
            res = await apiFetch("/api/v1/runtime/info", { cache: "no-store" });
        } catch (err) {
            return { state: "unavailable", message: err instanceof Error ? err.message : String(err) };
        }
        if (res.status === 401) return { state: "unauthenticated" };
        try {
            const env = (await res.json()) as Envelope<User>;
            if (res.ok && env.data) return { state: "authenticated", user: env.data };
            return { state: "unavailable", message: env.message || `HTTP ${res.status}` };
        } catch {
            return { state: "unavailable", message: `HTTP ${res.status}` };
        }
    },
};
