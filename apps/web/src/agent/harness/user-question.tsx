import { useState } from "react";
import { Button } from "@ocellus/design";
import { CheckGroup, ChoiceGroup } from "@ocellus/design";
import { Textarea } from "@ocellus/design";
import { useT } from "@/i18n";
import { joinAnswer } from "@/agent/lib/question-answer";
import { answerUserQuestion, type UserQuestion } from "@/agent/lib/questions";
import { submitOnShortcut } from "@/keyboard";

const optionOf = (option: UserQuestion["questions"][number]["options"][number]) => ({
    value: option.label,
    label: option.label,
    description: option.description,
});

export function UserQuestionForm({ request }: { request: UserQuestion }) {
    const t = useT();
    const [selected, setSelected] = useState<Record<string, string[]>>({});
    const [custom, setCustom] = useState<Record<string, string>>({});
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const [answered, setAnswered] = useState(false);
    const answers = Object.fromEntries(
        request.questions.map((q) => [q.question, joinAnswer(q, selected[q.question] ?? [], custom[q.question] ?? "")]),
    );
    if (answered || request.status === "answered")
        return <p className="text-sm text-muted-foreground">{t("question.answered")}</p>;
    if (request.status !== "open") return null;
    return (
        <form
            className="flex w-full min-w-0 flex-col gap-4"
            onKeyDown={submitOnShortcut}
            onSubmit={async (e) => {
                e.preventDefault();
                if (busy || Object.values(answers).some((v) => !v)) return;
                setBusy(true);
                setError("");
                try {
                    await answerUserQuestion(request.id, answers);
                    setAnswered(true);
                } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                } finally {
                    setBusy(false);
                }
            }}
        >
            {request.questions.map((q) => (
                <fieldset key={q.question} disabled={busy} className="flex min-w-0 flex-col gap-2">
                    <legend className="mb-2 max-w-full text-sm font-medium whitespace-pre-wrap wrap-anywhere">
                        {q.question}
                    </legend>
                    {q.multiSelect ? (
                        <CheckGroup
                            ariaLabel={q.question}
                            value={selected[q.question] ?? []}
                            onChange={(picked) => setSelected({ ...selected, [q.question]: picked })}
                            options={q.options.map(optionOf)}
                        />
                    ) : (
                        <ChoiceGroup
                            ariaLabel={q.question}
                            value={selected[q.question]?.[0] ?? ""}
                            onChange={(picked) => {
                                setSelected({ ...selected, [q.question]: [picked] });
                                setCustom({ ...custom, [q.question]: "" });
                            }}
                            options={q.options.map(optionOf)}
                        />
                    )}
                    <Textarea
                        aria-label={t("question.custom")}
                        placeholder={t("question.custom")}
                        value={custom[q.question] ?? ""}
                        onChange={(e) => {
                            setCustom({ ...custom, [q.question]: e.target.value });
                            if (!q.multiSelect) setSelected({ ...selected, [q.question]: [] });
                        }}
                    />
                </fieldset>
            ))}
            {error ? (
                <p role="alert" className="text-sm text-danger">
                    {error}
                </p>
            ) : null}
            <Button
                type="submit"
                size="sm"
                className="self-start"
                disabled={busy || Object.values(answers).some((v) => !v)}
            >
                {t("question.submit")}
            </Button>
        </form>
    );
}
