import { NodeDetail, NodeDetailSkeleton } from "./node-detail";

function DetailFrame({ children }) {
    return <div className="@container flex min-w-0 flex-col px-5 pt-5 pb-8">{children}</div>;
}

export function NodeViewLoading() {
    return (
        <DetailFrame>
            <NodeDetailSkeleton />
        </DetailFrame>
    );
}

/** 节点详情：单独成页时关联节点是链接，浮在 Graph 上时（onNavigate）就地换到该节点。 */
export function NodeView({ workspaceID, id, onNavigate }) {
    return (
        <DetailFrame>
            <NodeDetail workspaceID={workspaceID} id={id} onNavigate={onNavigate} />
        </DetailFrame>
    );
}
