import * as React from "react";
import { CircleSlash, MessagesSquare, Plus } from "lucide-react";
import { toast } from "sonner";
import {
    ActionsCell,
    DataRow,
    DataTable,
    Field,
    FormDialog,
    HeaderAction,
    Input,
    ListEmpty,
    SearchSelect,
    Segmented,
    SimpleTable,
    Textarea,
    TimeCell,
    TitleCell,
    searchKeywords,
    useLocalList,
} from "@ocellus/design";
import { useWorkspaceNav } from "@ocellus/runtime";
import { openNode, post, useMotiveTasks, useTeamOptions, useTeamState } from "./data";
import { KIND_ICON, Shape, StatusCell } from "./node-mark";
import { PAGE_SIZE, automatorOff, taskStatus } from "./workbench-model";
import { useResetOnOpen } from "./dialog-reset";
import { t } from "./i18n";

const LIVE = new Set(["ready", "running", "paused"]);
const TERMINAL = new Set(["succeeded", "abandoned"]);

/** 新建任务弹窗: 标题, 详情, 验收标准, 目标团队 (固定 goalID 时团队随之锁定). */
export function NewTaskDialog({ workspaceID, open, onOpenChange, goalID = null, lockedTeamID = 0, onCreated }) {
    const id = React.useId();
    const { teams } = useTeamState(workspaceID);
    const [title, setTitle] = React.useState("");
    const [detail, setDetail] = React.useState("");
    const [criteria, setCriteria] = React.useState("");
    const [teamID, setTeamID] = React.useState("");
    useResetOnOpen(open, `${goalID ?? ""}/${lockedTeamID}`, () => {
        setTitle("");
        setDetail("");
        setCriteria("");
        setTeamID("");
    });

    const effectiveTeam = lockedTeamID > 0 ? lockedTeamID : Number(teamID) || teams[0]?.id || 0;
    const teamOptions = useTeamOptions(open && !(lockedTeamID > 0) ? workspaceID : 0, effectiveTeam);
    const submit = async () => {
        const res = await post(workspaceID, "tasks", {
            title: title.trim(),
            detail: detail.trim(),
            criteria: criteria.trim(),
            ...(goalID ? { goal_id: goalID } : {}),
            ...(effectiveTeam > 0 ? { team_id: effectiveTeam } : {}),
        });
        if (!res.ok) return res.message;
        onCreated?.(res.data);
    };

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("tasks.new")}
            submitText={t("tasks.create")}
            canSubmit={Boolean(title.trim()) && (teams.length === 0 || effectiveTeam > 0)}
            onSubmit={submit}
        >
            <Field label={t("tasks.field.title")} htmlFor={`${id}-title`} required>
                <Input
                    id={`${id}-title`}
                    value={title}
                    onChange={(e) => setTitle(e.target.value)}
                    placeholder={t("tasks.field.titlePlaceholder")}
                    autoFocus
                    required
                />
            </Field>
            {teams.length > 0 && !(lockedTeamID > 0) ? (
                <Field label={t("tasks.field.team")} htmlFor={`${id}-team`} required>
                    <SearchSelect
                        id={`${id}-team`}
                        label={t("tasks.field.team")}
                        placeholder={t("tasks.field.teamPlaceholder")}
                        value={String(effectiveTeam || "")}
                        onChange={setTeamID}
                        {...teamOptions}
                    />
                </Field>
            ) : null}
            <Field label={t("tasks.field.detail")} htmlFor={`${id}-detail`}>
                <Textarea
                    id={`${id}-detail`}
                    value={detail}
                    onChange={(e) => setDetail(e.target.value)}
                    placeholder={t("tasks.field.detailPlaceholder")}
                    rows={4}
                />
            </Field>
            <Field label={t("tasks.field.criteria")} htmlFor={`${id}-criteria`}>
                <Textarea
                    id={`${id}-criteria`}
                    value={criteria}
                    onChange={(e) => setCriteria(e.target.value)}
                    placeholder={t("tasks.field.criteriaPlaceholder")}
                    rows={2}
                />
            </Field>
        </FormDialog>
    );
}

/** 可复用的任务表格: 黑板"任务"分类页用分页 DataTable, 目标详情内嵌用 SimpleTable (embedded). */
export function TaskListTable({
    workspaceID,
    items,
    loading = false,
    error = "",
    reload,
    openTab,
    teamNames,
    off = false,
    showGoal = true,
    empty,
    embedded = false,
    listKey = "",
}) {
    const nav = useWorkspaceNav();
    const paged = useLocalList(items, listKey, { pageSize: PAGE_SIZE });
    const [busyID, setBusyID] = React.useState("");
    const [prompt, setPrompt] = React.useState(null); // { kind: "cancel" | "retry", task }
    const [reason, setReason] = React.useState("");

    const runAction = async (task, action, body = {}) => {
        setBusyID(task.id);
        const res = await post(workspaceID, `tasks/${encodeURIComponent(task.id)}/${action}`, body);
        setBusyID("");
        if (!res.ok) {
            toast.error(res.message);
            return res.message;
        }
        reload?.();
    };

    const columns = [
        { key: "title", header: t("tasks.col.task") },
        { key: "status", header: t("list.col.status"), width: 112 },
        { key: "updated", header: t("list.col.time"), width: 112 },
        { key: "actions", header: t("assets.actions"), width: 128, align: "right" },
    ];

    const renderRows = (list) =>
        list.map((task) => {
            const shown = taskStatus(task, task.status, off);
            const taskNode = { kind: "task", state: shown.status };
            const open = openTab
                ? () =>
                      openNode(openTab, {
                          kind: "task",
                          id: task.id,
                          title: task.title,
                          short_id: task.code,
                      })
                : undefined;
            const teamLabel = task.team_id ? teamNames?.get(task.team_id) : "";
            const summary = task.error || task.result || task.summary || "";
            const busy = busyID === task.id;
            const rawStatus = task.dispatch_status || "";
            return (
                <DataRow key={task.id}>
                    <TitleCell
                        lead={<Shape node={taskNode} />}
                        title={task.title}
                        onOpen={open}
                        facts={[
                            task.code ? { text: task.code, className: "font-mono" } : "",
                            teamLabel || "",
                            showGoal && task.goal_title ? task.goal_title : "",
                            task.dispatches > 1 ? t("task.dispatches", { n: task.dispatches }) : "",
                            summary
                                ? {
                                      text: summary,
                                      className: task.error ? "text-warning" : undefined,
                                  }
                                : "",
                        ]}
                    />
                    <StatusCell node={taskNode} />
                    <TimeCell at={task.updated_at} />
                    <ActionsCell
                        primary={
                            rawStatus === "paused"
                                ? {
                                      label: t("tasks.action.continue"),
                                      disabled: busy,
                                      onSelect: () => void runAction(task, "continue"),
                                  }
                                : rawStatus === "failed" || rawStatus === "abandoned"
                                  ? {
                                        label: t("tasks.action.retry"),
                                        disabled: busy,
                                        onSelect: () => {
                                            setReason("");
                                            setPrompt({ kind: "retry", task });
                                        },
                                    }
                                  : rawStatus === "ready" || (rawStatus === "running" && !off)
                                    ? {
                                          label: t("tasks.action.pause"),
                                          disabled: busy,
                                          onSelect: () => void runAction(task, "pause"),
                                      }
                                    : null
                        }
                        more={[
                            task.session_id &&
                                nav && {
                                    label: t("tasks.action.session"),
                                    icon: MessagesSquare,
                                    onSelect: () => nav.openSession(task.session_id),
                                },
                            (LIVE.has(rawStatus) || rawStatus === "failed") && {
                                label: t("tasks.action.cancel"),
                                icon: CircleSlash,
                                danger: true,
                                disabled: busy,
                                onSelect: () => {
                                    setReason("");
                                    setPrompt({ kind: "cancel", task });
                                },
                            },
                        ]}
                    />
                </DataRow>
            );
        });

    return (
        <>
            {embedded ? (
                items.length > 0 ? (
                    <SimpleTable columns={columns}>{renderRows(items)}</SimpleTable>
                ) : (
                    empty
                )
            ) : (
                <DataTable columns={columns} list={{ ...paged, loading, error, reload }} empty={empty}>
                    {renderRows(paged.items)}
                </DataTable>
            )}
            {prompt ? (
                <FormDialog
                    open
                    onOpenChange={(v) => {
                        if (!v) setPrompt(null);
                    }}
                    title={t(prompt.kind === "retry" ? "tasks.retry.title" : "tasks.cancel.title")}
                    description={prompt.task.title}
                    submitText={t(prompt.kind === "retry" ? "tasks.action.retry" : "tasks.action.cancel")}
                    onSubmit={async () => {
                        const err = await runAction(prompt.task, prompt.kind, { reason: reason.trim() });
                        return err;
                    }}
                >
                    <Field
                        label={t(prompt.kind === "retry" ? "tasks.retry.reason" : "tasks.cancel.reason")}
                        htmlFor="task-action-reason"
                    >
                        <Textarea
                            id="task-action-reason"
                            value={reason}
                            onChange={(e) => setReason(e.target.value)}
                            placeholder={t(
                                prompt.kind === "retry"
                                    ? "tasks.retry.reasonPlaceholder"
                                    : "tasks.cancel.reasonPlaceholder",
                            )}
                            rows={3}
                            autoFocus
                        />
                    </Field>
                </FormDialog>
            ) : null}
        </>
    );
}

/** 黑板任务分类页 (由 WorkbenchPane 的 frame 承载页头与筛选行). */
export function TasksBoardSection({ workspaceID, openTab, query = "", onClearSearch, onChanged, frame }) {
    const resource = useMotiveTasks(workspaceID);
    const teamState = useTeamState(workspaceID);
    const off = automatorOff(teamState);
    const teamNames = React.useMemo(
        () => new Map((teamState.teams ?? []).map((tm) => [tm.id, tm.name])),
        [teamState.teams],
    );
    const [statusTab, setStatusTab] = React.useState("all");
    const [creating, setCreating] = React.useState(false);

    const all = resource.data?.items ?? [];
    const counts = React.useMemo(() => {
        let active = 0;
        let failed = 0;
        let finished = 0;
        for (const item of all) {
            const st = item.dispatch_status || item.status;
            if (LIVE.has(st)) active++;
            else if (st === "failed") failed++;
            else if (TERMINAL.has(st) || st === "completed") finished++;
        }
        return { all: all.length, active, failed, finished };
    }, [all]);

    const filtered = React.useMemo(() => {
        const inScope = all.filter((item) => {
            const st = item.dispatch_status || item.status;
            if (statusTab === "active" && !LIVE.has(st)) return false;
            if (statusTab === "failed" && st !== "failed") return false;
            if (statusTab === "finished" && !TERMINAL.has(st) && st !== "completed") return false;
            return true;
        });
        // 检索同宿主台账与会话工具: 分词, 命中任一词, 命中多的在前
        return searchKeywords(inScope, query, (item) => [
            item.title,
            item.code,
            item.goal_title,
            item.result,
            item.error,
        ]);
    }, [all, statusTab, query]);

    const refresh = () => {
        resource.reload();
        onChanged?.();
    };

    return frame({
        sub: (
            <Segmented
                ariaLabel={t("tasks.filter")}
                value={statusTab}
                onChange={setStatusTab}
                options={[
                    { value: "all", label: t("tasks.tab.all"), count: counts.all },
                    { value: "active", label: t("tasks.tab.active"), count: counts.active },
                    { value: "failed", label: t("tasks.tab.failed"), count: counts.failed },
                    { value: "finished", label: t("tasks.tab.finished"), count: counts.finished },
                ]}
            />
        ),
        create: (
            <HeaderAction primary icon={Plus} onClick={() => setCreating(true)}>
                {t("tasks.new")}
            </HeaderAction>
        ),
        body: (
            <>
                <TaskListTable
                    workspaceID={workspaceID}
                    items={filtered}
                    loading={resource.loading}
                    error={resource.error}
                    reload={refresh}
                    openTab={openTab}
                    teamNames={teamNames}
                    off={off}
                    listKey={`${statusTab}|${query}`}
                    empty={
                        query.trim() || statusTab !== "all" ? (
                            <ListEmpty
                                kind="filtered"
                                onClear={() => {
                                    onClearSearch?.();
                                    setStatusTab("all");
                                }}
                            />
                        ) : (
                            <ListEmpty kind="never" icon={KIND_ICON.task} noun={t("tasks.nouns")} />
                        )
                    }
                />
                <NewTaskDialog
                    workspaceID={workspaceID}
                    open={creating}
                    onOpenChange={setCreating}
                    onCreated={refresh}
                />
            </>
        ),
    });
}
