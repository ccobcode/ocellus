import {
    Band,
    Button,
    CodeBlock,
    ConfirmDialog,
    CopyButton,
    Field,
    FormDialog,
    formatTime,
    Input,
    ListEmpty,
    ListLine,
    ListLineAction,
    ListLineRow,
    SkeletonLines,
} from "@ocellus/design";
import { KeyRound, Plus, Trash2 } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import {
    createMCPToken,
    deleteMCPToken,
    type MCPToken,
    type MCPTokenCreated,
    mcpAddCommand,
    mcpClientConfig,
    useMCPTokens,
} from "@/ocellus/lib/client";

/** 组织的 MCP 令牌：外部 MCP 客户端凭它只读检索本组织。 */
export function MCPTokensBand({ organizationID }: { organizationID: number }) {
    const t = useT();
    const tokens = useMCPTokens(organizationID);
    const [creating, setCreating] = React.useState(false);
    const [created, setCreated] = React.useState<MCPTokenCreated | null>(null);
    const [pendingDelete, setPendingDelete] = React.useState<MCPToken | null>(null);
    const items = tokens.data?.items ?? [];

    return (
        <Band
            title={t("mcpTokens.title")}
            actions={
                <Button type="button" variant="outline" size="xs" onClick={() => setCreating(true)}>
                    <Plus className="size-3.5" />
                    {t("mcpTokens.create")}
                </Button>
            }
        >
            <div className="flex flex-col gap-2">
                {tokens.error && !tokens.data ? (
                    <ListEmpty kind="error" size="sm" message={tokens.error} onRetry={tokens.reload} />
                ) : !tokens.data ? (
                    <SkeletonLines lines={2} />
                ) : items.length > 0 ? (
                    <ListLine>
                        {items.map((token) => (
                            <ListLineRow
                                key={token.id}
                                lead={<KeyRound aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />}
                                title={<span className="truncate">{token.name}</span>}
                                meta={
                                    <span className="text-xs text-muted-foreground tabular-nums">
                                        {formatTime(token.created_at)}
                                    </span>
                                }
                                actions={
                                    <ListLineAction
                                        icon={Trash2}
                                        label={t("mcpTokens.delete.title")}
                                        danger
                                        onClick={() => setPendingDelete(token)}
                                    />
                                }
                            />
                        ))}
                    </ListLine>
                ) : null}
                <p className="text-xs text-muted-foreground">{t("mcpTokens.hint")}</p>
            </div>

            <CreateTokenDialog
                open={creating}
                onOpenChange={setCreating}
                organizationID={organizationID}
                onCreated={setCreated}
            />
            <TokenDialog created={created} onClose={() => setCreated(null)} />
            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("mcpTokens.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteMCPToken(organizationID, pendingDelete.id);
                    return res.ok ? undefined : res.message;
                }}
            >
                {pendingDelete ? t("mcpTokens.delete.desc", { name: pendingDelete.name }) : null}
            </ConfirmDialog>
        </Band>
    );
}

function CreateTokenDialog({
    open,
    onOpenChange,
    organizationID,
    onCreated,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
    onCreated: (created: MCPTokenCreated) => void;
}) {
    const t = useT();
    const [name, setName] = React.useState("");
    const inputID = React.useId();
    React.useEffect(() => {
        if (open) setName("");
    }, [open]);
    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("mcpTokens.create")}
            submitText={t("mcpTokens.create")}
            canSubmit={Boolean(name.trim())}
            onSubmit={async () => {
                const res = await createMCPToken(organizationID, name.trim());
                if (!res.ok) return res.message;
                if (res.data) onCreated(res.data);
                return undefined;
            }}
        >
            <Field label={t("mcpTokens.name")} htmlFor={inputID} required>
                <Input
                    id={inputID}
                    autoFocus
                    maxLength={64}
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="claude-code"
                />
            </Field>
        </FormDialog>
    );
}

function TokenDialog({ created, onClose }: { created: MCPTokenCreated | null; onClose: () => void }) {
    const t = useT();
    const inputID = React.useId();
    const token = created?.token ?? "";
    const origin = window.location.origin;
    return (
        <FormDialog
            open={created !== null}
            onOpenChange={(open) => !open && onClose()}
            title={t("mcpTokens.token.title")}
            description={created?.mcp_token.name}
            submitText={t("common.confirm")}
            onSubmit={async () => undefined}
        >
            <Field label={t("mcpTokens.token.label")} htmlFor={inputID} hint={t("mcpTokens.token.once")}>
                <div className="flex items-center gap-1">
                    <Input
                        id={inputID}
                        readOnly
                        value={token}
                        className="font-mono"
                        onFocus={(e) => e.target.select()}
                    />
                    <CopyButton value={token} />
                </div>
            </Field>
            <Field label="Claude Code">
                <CodeBlock value={mcpAddCommand(origin, token)} lang="sh" />
            </Field>
            <Field label={t("mcpTokens.token.otherClients")}>
                <CodeBlock value={mcpClientConfig(origin, token)} lang="json" />
            </Field>
        </FormDialog>
    );
}
