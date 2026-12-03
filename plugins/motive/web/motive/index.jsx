import {
    BrainCircuit,
    Combine,
    FilePen,
    FlaskConical,
    Hammer,
    Hash,
    LayoutList,
    ShieldCheck,
    Target,
    Telescope,
    Waypoints,
} from "lucide-react";
import { useLocale, useT } from "@ocellus/runtime";
import { toast } from "sonner";
import { GoalsPane, NewGoalAction } from "./goals-pane";
import { DICTS, setTranslator, t } from "./i18n";
import { NodeView, NodeViewLoading } from "./node-view";
import { KIND_ICON, Shape } from "./node-mark";
import { RelationChainPane, RelationChainSkeleton } from "./relation-chain";
import { WorkbenchPane } from "./workbench";

const localized = (Component) =>
    function Localized(props) {
        setTranslator(useT(DICTS), useLocale());
        return <Component {...props} />;
    };

/** 插件前端入口: 导出分区表 (goals / workbench / graph), 节点详情视图 (node), 图标与工具渲染规格. */
const panes = {
    goals: { component: localized(GoalsPane), icon: Target, flush: true },
    workbench: { component: localized(WorkbenchPane), icon: LayoutList, flush: true },
    graph: {
        component: localized(RelationChainPane),
        loading: localized(RelationChainSkeleton),
        icon: Waypoints,
        flush: true,
    },
    node: { component: localized(NodeView), loading: localized(NodeViewLoading), icon: Waypoints },
};
export default panes;

function OverviewNewGoal({ workspaceID }) {
    return (
        <NewGoalAction
            workspaceID={workspaceID}
            onCreated={(goal) => toast.success(t("goals.created", { title: goal?.title ?? "" }))}
        />
    );
}

/** 供宿主挂载的页头操作 (组织概览挂载 goal-new). */
export const actions = {
    "goal-new": localized(OverviewNewGoal),
};

export const icons = {
    "brain-circuit": BrainCircuit,
    telescope: Telescope,
    hammer: Hammer,
    "shield-check": ShieldCheck,
    combine: Combine,
    "file-pen": FilePen,
};

/** 交卷工具在会话时间线上单独成行渲染. */
export const tools = {
    task_finish: { standalone: true },
    goal_review_submit: { standalone: true },
};

function RefMark({ entry }) {
    const meta = entry?.meta;
    if (!meta?.kind) return null;
    return <Shape node={{ kind: meta.kind, state: meta.status ?? "" }} className="size-3" />;
}

const kindMark = (kind) =>
    function KindMark({ entry }) {
        return <Shape node={{ kind, state: entry?.meta?.status ?? "" }} className="size-3" />;
    };

export const mentions = {
    goal: { icon: KIND_ICON.goal, Mark: kindMark("goal") },
    knowledge: { icon: KIND_ICON.knowledge, Mark: kindMark("knowledge") },
    finding: { icon: KIND_ICON.finding, Mark: kindMark("finding") },
    hypothesis: { icon: FlaskConical, Mark: kindMark("hypothesis") },
    task: { icon: KIND_ICON.task, Mark: kindMark("task") },
    log: { icon: KIND_ICON.log, Mark: kindMark("log") },
    resource: { icon: KIND_ICON.resource, Mark: kindMark("resource") },
    host: { icon: KIND_ICON.host, Mark: kindMark("host") },
    asset: { icon: KIND_ICON.asset, Mark: kindMark("asset") },
    ref: { icon: Hash, Mark: RefMark },
};
