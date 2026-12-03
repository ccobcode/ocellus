import { command } from "@/lib/use-list";

const AGENT = "/api/v1/agent";

export interface UserQuestion {
    id: number;
    workspace_id: number;
    session_id: number;
    tool_use_id: string;
    questions: {
        question: string;
        header: string;
        options: { label: string; description: string }[];
        multiSelect: boolean;
    }[];
    status: "open" | "answered" | "cancelled";
    answers?: Record<string, string>;
    answered_by?: string;
    created_at: string;
    answered_at?: string;
}

export async function answerUserQuestion(id: number, answers: Record<string, string>) {
    const res = await command<UserQuestion>(`${AGENT}/questions/${id}/answer`, "POST", { answers });
    if (!res.ok) throw new Error(res.message);
    return res.data;
}
