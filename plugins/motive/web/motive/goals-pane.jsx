import * as React from "react";
import { CircleSlash, Database, PenLine, Pencil, Plus, ScanSearch, Server, UserCog } from "lucide-react";
import { toast } from "sonner";
import {
    ActionsCell,
    Button,
    ChoiceGroup,
    DataRow,
    DataTable,
    EMPTY_TEXT,
    Field,
    FilterSearchSelect,
    FormDialog,
    HeaderAction,
    Input,
    LedgerLayout,
    ListEmpty,
    SearchSelect,
    Segmented,
    TextCell,
    Textarea,
    TimeCell,
    TitleCell,
    cn,
    searchWidth,
    useLocalList,
} from "@ocellus/design";
import { openNode, post, put, useGoalOptions, useMotiveGoals, useTeamOptions, useTeamState } from "./data";
import { useResetOnOpen } from "./dialog-reset";
import { SearchField } from "./search-field";
import { NewTaskDialog } from "./tasks-pane";
import { KIND_ICON, Shape, StatusCell } from "./node-mark";
import { PAGE_SIZE } from "./workbench-model";
import { t } from "./i18n";

/** 新建目标页头主操作与弹框 (目标台账与组织概览共用); 传入 open/onOpenChange 时由调用方控制弹框 (如空态按钮). */
export function NewGoalAction({ workspaceID, onCreated, open: shown, onOpenChange }) {
    const [own, setOwn] = React.useState(false);
    const open = shown ?? own;
    const setOpen = onOpenChange ?? setOwn;
    return (
        <>
            <HeaderAction primary icon={Plus} data-goal-new="" onClick={() => setOpen(true)}>
                {t("goals.new")}
            </HeaderAction>
            <NewGoalDialog workspaceID={workspaceID} open={open} onOpenChange={setOpen} onCreated={onCreated} />
        </>
    );
}

const GOAL_TYPES = ["full", "server", "admin", "data", "custom"];
const TYPE_ICON = { full: ScanSearch, server: Server, admin: UserCog, data: Database, custom: PenLine };

const oneLine = (value) => value.trim().split(/\s+/).filter(Boolean).join(" ");

/** 新建目标弹框: 支持预设与自定义目标 (切到自定义时预填当前预设原文) 及归属团队/上级目标配置. */
function NewGoalDialog({ workspaceID, open, onOpenChange, onCreated }) {
    const id = React.useId();
    const { teams } = useTeamState(workspaceID);
    const [type, setType] = React.useState("full");
    const [custom, setCustom] = React.useState("");
    const [teamID, setTeamID] = React.useState("");
    const [parentID, setParentID] = React.useState("none");
    const [remark, setRemark] = React.useState("");
    const [hasOpenGoals, setHasOpenGoals] = React.useState(false);
    useResetOnOpen(open, workspaceID, () => {
        setType("full");
        setCustom("");
        setTeamID("");
        setParentID("none");
        setRemark("");
        setHasOpenGoals(false);
    });

    const effectiveTeam = Number(teamID) || teams[0]?.id || 0;
    const teamOptions = useTeamOptions(open ? workspaceID : 0, effectiveTeam);
    const parentOptions = useGoalOptions(open ? workspaceID : 0, "open", parentID === "none" ? "" : parentID);
    // 存在进行中目标后固定显示上级目标选择器, 避免搜索无结果时闪隐.
    if (!hasOpenGoals && parentOptions.options.length > 0) setHasOpenGoals(true);

    const presetText = (value) => t(`goals.type.${value}.goal`);
    const title = type === "custom" ? oneLine(custom) : presetText(type);
    const choose = (next) => {
        if (next === "custom" && type !== "custom" && !custom.trim()) setCustom(presetText(type));
        setType(next);
    };

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("goals.new")}
            submitText={t("goals.create")}
            canSubmit={Boolean(title) && (teams.length === 0 || effectiveTeam > 0)}
            onSubmit={async () => {
                const res = await post(workspaceID, "goals", {
                    title,
                    remark: remark.trim(),
                    ...(effectiveTeam > 0 ? { team_id: effectiveTeam } : {}),
                    ...(parentID && parentID !== "none" ? { parent_goal_id: parentID } : {}),
                });
                if (!res.ok) return res.message;
                onCreated?.(res.data);
            }}
        >
            <Field label={t("goals.field.type")} hint={t("goals.field.typeHint")}>
                <ChoiceGroup
                    layout="tiles"
                    columns={2}
                    value={type}
                    onChange={choose}
                    ariaLabel={t("goals.field.type")}
                    options={GOAL_TYPES.map((value) =>
                        value === "custom"
                            ? {
                                  value,
                                  label: t("goals.type.custom"),
                                  icon: TYPE_ICON.custom,
                                  separated: true,
                                  detail: (
                                      <Textarea
                                          id={`${id}-custom`}
                                          rows={3}
                                          value={custom}
                                          onChange={(e) => setCustom(e.target.value)}
                                          placeholder={t("goals.type.custom.placeholder")}
                                          aria-label={t("goals.type.custom")}
                                      />
                                  ),
                              }
                            : {
                                  value,
                                  label: t(`goals.type.${value}`),
                                  description: presetText(value),
                                  icon: TYPE_ICON[value],
                                  note: value === "full" ? t("goals.type.default") : undefined,
                              },
                    )}
                />
            </Field>
            {teams.length > 0 ? (
                <Field label={t("goals.field.team")} htmlFor={`${id}-team`} required>
                    <SearchSelect
                        id={`${id}-team`}
                        label={t("goals.field.team")}
                        placeholder={t("tasks.field.teamPlaceholder")}
                        value={String(effectiveTeam || "")}
                        onChange={setTeamID}
                        {...teamOptions}
                    />
                </Field>
            ) : null}
            {hasOpenGoals ? (
                <Field label={t("goals.field.parent")} htmlFor={`${id}-parent`}>
                    <SearchSelect
                        id={`${id}-parent`}
                        label={t("goals.field.parent")}
                        value={parentID}
                        onChange={setParentID}
                        leading={[{ key: "none", label: t("goals.field.noParent") }]}
                        {...parentOptions}
                    />
                </Field>
            ) : null}
            <Field label={t("goals.field.remark")} htmlFor={`${id}-remark`}>
                <Textarea
                    id={`${id}-remark`}
                    value={remark}
                    onChange={(e) => setRemark(e.target.value)}
                    placeholder={t("goals.field.remarkPlaceholder")}
                    rows={3}
                />
            </Field>
        </FormDialog>
    );
}

export function GoalEditDialog({ workspaceID, open, onOpenChange, goal, onSaved }) {
    const id = React.useId();
    const [title, setTitle] = React.useState("");
    const [remark, setRemark] = React.useState("");

    useResetOnOpen(open, goal?.id, () => {
        setTitle(goal?.title ?? "");
        setRemark(goal?.remark ?? "");
    });

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("goals.edit.title")}
            submitText={t("goals.save")}
            canSubmit={Boolean(title.trim())}
            onSubmit={async () => {
                if (!goal) return undefined;
                const res = await put(workspaceID, `goals/${encodeURIComponent(goal.id)}`, {
                    title: title.trim(),
                    remark: remark.trim(),
                });
                if (!res.ok) return res.message;
                onSaved?.(res.data);
            }}
        >
            <Field label={t("goals.field.title")} htmlFor={`${id}-title`} required>
                <Input
                    id={`${id}-title`}
                    value={title}
                    onChange={(e) => setTitle(e.target.value)}
                    placeholder={t("goals.field.titlePlaceholder")}
                    autoFocus
                    required
                />
            </Field>
            <Field label={t("goals.field.remark")} htmlFor={`${id}-remark`}>
                <Textarea
                    id={`${id}-remark`}
                    value={remark}
                    onChange={(e) => setRemark(e.target.value)}
                    placeholder={t("goals.field.remarkPlaceholder")}
                    rows={4}
                />
            </Field>
        </FormDialog>
    );
}

export function GoalFinishDialog({ workspaceID, goal, open, onOpenChange, onSaved }) {
    const id = React.useId();
    const [summary, setSummary] = React.useState("");

    useResetOnOpen(open, goal?.id, () => setSummary(""));

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("goals.finish.title")}
            description={goal?.title ?? ""}
            submitText={t("goals.action.finish")}
            canSubmit={Boolean(summary.trim())}
            onSubmit={async () => {
                if (!goal) return undefined;
                const res = await post(workspaceID, `goals/${encodeURIComponent(goal.id)}/finish`, {
                    summary: summary.trim(),
                });
                if (!res.ok) return res.message;
                onSaved?.(res.data);
            }}
        >
            <Field label={t("goals.finish.summary")} htmlFor={`${id}-summary`} required>
                <Textarea
                    id={`${id}-summary`}
                    value={summary}
                    onChange={(e) => setSummary(e.target.value)}
                    placeholder={t("goals.finish.summaryPlaceholder")}
                    rows={4}
                    autoFocus
                    required
                />
            </Field>
        </FormDialog>
    );
}

export function GoalAbandonDialog({ workspaceID, goal, open, onOpenChange, onSaved }) {
    const id = React.useId();
    const [reason, setReason] = React.useState("");

    useResetOnOpen(open, goal?.id, () => setReason(""));

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("goals.abandon.title")}
            description={goal?.title ?? ""}
            submitText={t("goals.action.abandon")}
            onSubmit={async () => {
                if (!goal) return undefined;
                const res = await put(workspaceID, `goals/${encodeURIComponent(goal.id)}`, {
                    status: "abandoned",
                    reason: reason.trim(),
                });
                if (!res.ok) return res.message;
                onSaved?.(res.data);
            }}
        >
            <Field label={t("goals.abandon.reason")} htmlFor={`${id}-reason`}>
                <Textarea
                    id={`${id}-reason`}
                    value={reason}
                    onChange={(e) => setReason(e.target.value)}
                    placeholder={t("goals.abandon.reasonPlaceholder")}
                    rows={3}
                    autoFocus
                />
            </Field>
        </FormDialog>
    );
}

/** 目标一级分区: 展示与管理当前工作空间 Motive 目标. */
export function GoalsPane({ workspaceID, openTab }) {
    const resource = useMotiveGoals(workspaceID);
    const { teams } = useTeamState(workspaceID);
    const teamNames = React.useMemo(() => new Map((teams ?? []).map((tm) => [tm.id, tm.name])), [teams]);
    const [statusTab, setStatusTab] = React.useState("all");
    const [teamFilter, setTeamFilter] = React.useState("");
    const teamFilterOptions = useTeamOptions(workspaceID, teamFilter);
    const [query, setQuery] = React.useState("");
    const [editing, setEditing] = React.useState(null);
    const [finishing, setFinishing] = React.useState(null);
    const [abandoning, setAbandoning] = React.useState(null);
    const [tasking, setTasking] = React.useState(null);
    const [creating, setCreating] = React.useState(false);
    const [busyID, setBusyID] = React.useState("");
    const searchRef = React.useRef(null);

    const all = resource.data?.items ?? [];
    const counts = React.useMemo(() => {
        let open = 0;
        let met = 0;
        let abandoned = 0;
        for (const item of all) {
            if (item.status === "open") open++;
            else if (item.status === "met") met++;
            else if (item.status === "abandoned") abandoned++;
        }
        return { all: all.length, open, met, abandoned };
    }, [all]);

    const filtered = React.useMemo(() => {
        const needle = query.trim().toLowerCase();
        const teamID = Number(teamFilter) || 0;
        return all.filter((item) => {
            if (statusTab !== "all" && item.status !== statusTab) return false;
            if (teamID > 0 && item.team_id !== teamID) return false;
            if (!needle) return true;
            return [
                item.title,
                item.code,
                item.remark,
                item.finish_summary,
                item.closed_reason,
                item.parent_goal_title,
                teamNames.get(item.team_id),
            ]
                .filter(Boolean)
                .some((v) => String(v).toLowerCase().includes(needle));
        });
    }, [all, statusTab, teamFilter, query, teamNames]);

    const paged = useLocalList(filtered, `${workspaceID}|${statusTab}|${teamFilter}|${query}`, { pageSize: PAGE_SIZE });

    const reopen = async (goal) => {
        setBusyID(goal.id);
        const res = await put(workspaceID, `goals/${encodeURIComponent(goal.id)}`, { status: "open" });
        setBusyID("");
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        resource.reload();
    };

    const onKeyDown = (event) => {
        const typing = event.target.closest?.("input, textarea, [contenteditable], [role='dialog']");
        if (event.key === "/" && !typing) {
            event.preventDefault();
            searchRef.current?.focus();
        }
    };

    const columns = [
        { key: "title", header: t("goals.col.goal") },
        { key: "tasks", header: t("goals.col.tasks"), width: 112 },
        { key: "status", header: t("list.col.status"), width: 112 },
        { key: "updated", header: t("list.col.time"), width: 112 },
        { key: "actions", header: t("assets.actions"), width: 124, align: "right" },
    ];

    return (
        // biome-ignore lint/a11y/noStaticElementInteractions: 分区的快捷键 (如 / 聚焦搜索) 从里面的控件冒泡上来处理, 这一块本身不可聚焦
        <div className="flex min-h-0 min-w-0 flex-1 flex-col outline-none" onKeyDown={onKeyDown}>
            <LedgerLayout
                title={t("goals.title")}
                tabs={
                    <Segmented
                        ariaLabel={t("goals.filter")}
                        value={statusTab}
                        onChange={setStatusTab}
                        options={[
                            { value: "all", label: t("goals.tab.all"), count: counts.all },
                            { value: "open", label: t("goals.tab.open"), count: counts.open },
                            { value: "met", label: t("goals.tab.met"), count: counts.met },
                            { value: "abandoned", label: t("goals.tab.abandoned"), count: counts.abandoned },
                        ]}
                    />
                }
                search={
                    <SearchField
                        value={query}
                        label={t("goals.search")}
                        placeholder={t("goals.searchPlaceholder")}
                        inputRef={searchRef}
                        onChange={setQuery}
                        onKeyDown={(event) => {
                            if (event.key !== "Escape") return;
                            setQuery("");
                            event.currentTarget.blur();
                            event.preventDefault();
                            event.stopPropagation();
                        }}
                        className={searchWidth}
                    />
                }
                filters={
                    teams.length > 1 ? (
                        <FilterSearchSelect
                            label={t("goals.filter.team")}
                            value={teamFilter}
                            onChange={setTeamFilter}
                            {...teamFilterOptions}
                            options={teamFilterOptions.options.map((o) => ({
                                ...o,
                                count: all.filter((g) => String(g.team_id) === o.key).length,
                            }))}
                        />
                    ) : null
                }
                create={
                    <NewGoalAction
                        workspaceID={workspaceID}
                        open={creating}
                        onOpenChange={setCreating}
                        onCreated={() => resource.reload()}
                    />
                }
            >
                <section aria-label={t("goals.title")} className="flex min-h-0 min-w-0 flex-1 flex-col">
                    <DataTable
                        columns={columns}
                        list={{
                            ...paged,
                            loading: resource.loading && !resource.data,
                            error: resource.error,
                            reload: resource.reload,
                        }}
                        empty={
                            query.trim() || statusTab !== "all" || teamFilter ? (
                                <ListEmpty
                                    kind="filtered"
                                    onClear={() => {
                                        setQuery("");
                                        setStatusTab("all");
                                        setTeamFilter("");
                                    }}
                                />
                            ) : (
                                <ListEmpty
                                    kind="never"
                                    icon={KIND_ICON.goal}
                                    noun={t("goals.nouns")}
                                    action={
                                        <Button size="sm" onClick={() => setCreating(true)}>
                                            <Plus className="size-3.5" />
                                            {t("goals.new")}
                                        </Button>
                                    }
                                />
                            )
                        }
                    >
                        {paged.items.map((goal) => {
                            const node = { kind: "goal", state: goal.status };
                            const open = openTab
                                ? () =>
                                      openNode(openTab, {
                                          kind: "goal",
                                          id: goal.id,
                                          title: goal.title,
                                          short_id: goal.code,
                                      })
                                : undefined;
                            const teamLabel = goal.team_id ? teamNames.get(goal.team_id) : "";
                            const detailText = goal.finish_summary || goal.closed_reason || goal.remark || "";
                            const busy = busyID === goal.id;
                            return (
                                <DataRow key={goal.id}>
                                    <TitleCell
                                        lead={<Shape node={node} />}
                                        title={goal.title}
                                        onOpen={open}
                                        facts={[
                                            goal.code ? { text: goal.code, className: "font-mono" } : "",
                                            teamLabel || "",
                                            goal.parent_goal_title
                                                ? t("goals.subOf", { title: goal.parent_goal_title })
                                                : "",
                                            goal.sub_goals > 0 ? t("goals.subCount", { count: goal.sub_goals }) : "",
                                            detailText,
                                        ]}
                                    />
                                    <TextCell
                                        className={cn("tabular-nums", goal.tasks_active > 0 && "text-foreground")}
                                    >
                                        {goal.tasks_total > 0
                                            ? goal.tasks_active > 0
                                                ? `${goal.tasks_active}/${goal.tasks_total}`
                                                : String(goal.tasks_total)
                                            : EMPTY_TEXT}
                                    </TextCell>
                                    <StatusCell node={node} />
                                    <TimeCell at={goal.updated_at} />
                                    <ActionsCell
                                        primary={
                                            goal.status === "open"
                                                ? {
                                                      label: t("goals.action.finish"),
                                                      disabled: busy,
                                                      onSelect: () => setFinishing(goal),
                                                  }
                                                : {
                                                      label: t("goals.action.reopen"),
                                                      disabled: busy,
                                                      onSelect: () => void reopen(goal),
                                                  }
                                        }
                                        more={
                                            goal.status === "open"
                                                ? [
                                                      {
                                                          label: t("tasks.new"),
                                                          icon: Plus,
                                                          disabled: busy,
                                                          onSelect: () => setTasking(goal),
                                                      },
                                                      {
                                                          label: t("goals.action.edit"),
                                                          icon: Pencil,
                                                          disabled: busy,
                                                          onSelect: () => setEditing(goal),
                                                      },
                                                      {
                                                          label: t("goals.action.abandon"),
                                                          icon: CircleSlash,
                                                          danger: true,
                                                          disabled: busy,
                                                          onSelect: () => setAbandoning(goal),
                                                      },
                                                  ]
                                                : []
                                        }
                                    />
                                </DataRow>
                            );
                        })}
                    </DataTable>
                </section>
            </LedgerLayout>

            <GoalEditDialog
                workspaceID={workspaceID}
                open={Boolean(editing)}
                onOpenChange={(v) => {
                    if (!v) setEditing(null);
                }}
                goal={editing}
                onSaved={() => resource.reload()}
            />
            <GoalFinishDialog
                workspaceID={workspaceID}
                goal={finishing}
                open={Boolean(finishing)}
                onOpenChange={(v) => {
                    if (!v) setFinishing(null);
                }}
                onSaved={() => resource.reload()}
            />
            <GoalAbandonDialog
                workspaceID={workspaceID}
                goal={abandoning}
                open={Boolean(abandoning)}
                onOpenChange={(v) => {
                    if (!v) setAbandoning(null);
                }}
                onSaved={() => resource.reload()}
            />
            <NewTaskDialog
                workspaceID={workspaceID}
                open={Boolean(tasking)}
                onOpenChange={(v) => {
                    if (!v) setTasking(null);
                }}
                goalID={tasking?.id ?? null}
                lockedTeamID={tasking?.team_id ?? 0}
                onCreated={() => resource.reload()}
            />
        </div>
    );
}
