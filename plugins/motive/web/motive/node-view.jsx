import * as React from "react";
import { requestGraphGo } from "./data";
import { NodeDetail, NodeDetailSkeleton } from "./node-detail";

function DetailFrame({ children }) {
    return (
        <div className="@container flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto px-5 pt-4 pb-8">{children}</div>
    );
}

export function NodeViewLoading() {
    return (
        <DetailFrame>
            <NodeDetailSkeleton />
        </DetailFrame>
    );
}

export function NodeView({ workspaceID, id, onNavigate }) {
    const [current, setCurrent] = React.useState(id);
    React.useEffect(() => setCurrent(id), [id]);
    const go = (nodeID) => {
        if (onNavigate) return onNavigate(nodeID);
        requestGraphGo(nodeID);
        setCurrent(nodeID);
    };
    return (
        <DetailFrame>
            <NodeDetail workspaceID={workspaceID} id={current} onNavigate={go} />
        </DetailFrame>
    );
}
