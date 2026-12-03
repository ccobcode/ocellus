import { GitBranch, PanelRightClose, PanelRightOpen } from "lucide-react";
import { useActiveTab, defineWorkspaceBottomPanel, defineWorkspaceRightView } from "@/window";
import { FilesPanel } from "./files-panel";
import { GitPanel } from "./git-panel";
import { useReveal } from "./signals";
import { TerminalToggle } from "./terminal-panel";
import { WorkspaceTerminal } from "./workspace-terminals";

function FilesView({ workspaceID, open }: { workspaceID: number; open: boolean }) {
    const active = useActiveTab();
    return (
        <FilesPanel
            workspaceID={workspaceID}
            closed={!open}
            active={active?.kind === "file" ? active.path : null}
            reveal={useReveal(workspaceID)}
        />
    );
}

function GitView({ workspaceID, open }: { workspaceID: number; open: boolean }) {
    return <GitPanel workspaceID={workspaceID} open={open} />;
}

export function contributeEditorPanels() {
    defineWorkspaceBottomPanel("terminal", {
        order: 10,
        shortcut: "terminal.toggle",
        toggle: ({ open, onToggle, disabled }) => (
            <TerminalToggle open={open} onToggle={onToggle} disabled={disabled} />
        ),
        render: ({ workspaceID, open, close }) => (
            <WorkspaceTerminal workspaceID={workspaceID} open={open} onClose={close} />
        ),
    });
    defineWorkspaceRightView("files", {
        order: 20,
        shortcut: "files.toggle",
        icon: (open) => (open ? <PanelRightClose className="size-3.5" /> : <PanelRightOpen className="size-3.5" />),
        label: (open, t) => (open ? t("files.hide") : t("files.show")),
        render: (ctx) => <FilesView {...ctx} />,
    });
    defineWorkspaceRightView("git", {
        order: 30,
        shortcut: "git.toggle",
        icon: () => <GitBranch className="size-3.5" />,
        label: (open, t) => (open ? t("git.hide") : t("git.show")),
        render: (ctx) => <GitView {...ctx} />,
    });
}
