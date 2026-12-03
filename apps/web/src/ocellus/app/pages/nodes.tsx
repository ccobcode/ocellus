import {
    ActionsCell,
    Button,
    cn,
    CodeBlock,
    ConfirmDialog,
    CopyButton,
    DataRow,
    DataTable,
    Field,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    LedgerLayout,
    ListEmpty,
    SearchSelect,
    TableCell,
    TextCell,
    TimeCell,
    TitleCell,
    useLocalList,
} from "@ocellus/design";
import { ArrowLeftRight, Ban, Plus, Server, Trash2, Waypoints } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { Link, useRouter } from "@/navigation";
import { CreatePrivateNetworkDialog } from "@/ocellus/app/pages/organization-networks";
import { graphHref } from "@/ocellus/app/places";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { NetworkKeyTag, NODE_VISUAL, nodeState, StatusBadge } from "@/ocellus/components/status";
import {
    createNode,
    type NodeCreated,
    deleteNode,
    networkOption,
    nodeInstallCommand,
    revokeNode,
    type Node,
    updateNodeNetwork,
    useNetworkOptions,
    useNetworks,
    useNodes,
} from "@/ocellus/lib/client";
import { useSectionTabs } from "@/ocellus/app/section-tabs";

export function NodesPage({ organizations = [] }: { organizations?: Organization[] }) {
    const t = useT();
    const router = useRouter();
    const sections = useSectionTabs("nodes");
    const { data, loading, error, reload } = useNodes({ poll: true });
    const networksRes = useNetworks(0);
    const networks = networksRes.data ?? [];
    const netByID = React.useMemo(() => new Map(networks.map((n) => [n.id, n])), [networks]);
    const orgByID = React.useMemo(() => new Map(organizations.map((o) => [o.id, o])), [organizations]);

    const [createOpen, setCreateOpen] = React.useState(false);
    const [created, setCreated] = React.useState<NodeCreated | null>(null);
    const [switchingNode, setSwitchingNode] = React.useState<Node | null>(null);
    const [pendingRevoke, setPendingRevoke] = React.useState<Node | null>(null);
    const [pendingDelete, setPendingDelete] = React.useState<Node | null>(null);

    const nodes = data ?? [];
    const rows = useLocalList(nodes, "nodes", {
        sorts: {
            last_heartbeat_at: (n) => (n.last_heartbeat_at ? Date.parse(n.last_heartbeat_at) : null),
            created_at: (n) => Date.parse(n.created_at),
        },
    });

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("nodes.title")}
            description={t("nodes.subtitle")}
            sections={sections}
            refresh={{ loading, reload }}
            create={
                <HeaderAction icon={Plus} primary onClick={() => setCreateOpen(true)}>
                    {t("nodes.create")}
                </HeaderAction>
            }
        >
            {error && data ? <InlineError message={error} onRetry={reload} /> : null}

            <DataTable
                columns={[
                    { key: "node", header: t("nodes.col.node") },
                    { key: "network", header: t("nodes.col.network"), width: 190 },
                    { key: "status", header: t("nodes.col.status"), width: 130 },
                    { key: "version", header: t("nodes.col.version"), width: 120 },
                    { key: "tasks", header: t("nodes.col.tasks"), width: 110 },
                    { key: "heartbeat", header: t("nodes.col.heartbeat"), width: 130, sort: "last_heartbeat_at" },
                    { key: "created", header: t("nodes.col.created"), width: 130, sort: "created_at" },
                    { key: "actions", header: t("common.actions"), width: 72, align: "right" },
                ]}
                list={{ ...rows, loading: loading && !data, error: data ? null : error, reload }}
                empty={
                    <ListEmpty
                        kind="never"
                        icon={Server}
                        noun={t("nodes.noun")}
                        hint={t("nodes.hint")}
                        action={
                            <Button size="sm" onClick={() => setCreateOpen(true)}>
                                <Plus className="size-3.5" />
                                {t("nodes.create")}
                            </Button>
                        }
                    />
                }
            >
                {rows.items.map((n) => {
                    const state = nodeState(n);
                    const net = netByID.get(n.network_id ?? 1);
                    const netKey = net?.key ?? "public";
                    const netHref =
                        net?.organization_id && net.id > 1 ? graphHref(net.organization_id, `network:${net.id}`) : null;
                    return (
                        <DataRow key={n.id}>
                            <TitleCell
                                title={
                                    <span className={cn(state === "revoked" && "text-muted-foreground")}>{n.name}</span>
                                }
                                hint={n.name}
                                facts={[
                                    n.instance_name,
                                    n.instance_id ? { text: n.instance_id.slice(0, 8), className: "font-mono" } : null,
                                ]}
                            />
                            <TableCell className="max-w-0">
                                {netHref && net ? (
                                    <Link
                                        href={netHref}
                                        onClick={(e) => e.stopPropagation()}
                                        className="focus-ring inline-flex max-w-full rounded-full"
                                        title={
                                            net.organization_id
                                                ? `${orgByID.get(net.organization_id)?.name ?? `#${net.organization_id}`} · ${net.name}`
                                                : netKey
                                        }
                                    >
                                        <NetworkKeyTag networkKey={netKey} kind={net.kind} />
                                    </Link>
                                ) : (
                                    <NetworkKeyTag networkKey={netKey} kind={net?.kind ?? "public"} />
                                )}
                            </TableCell>
                            <TextCell>
                                <span
                                    title={
                                        state === "upgrade"
                                            ? t("nodes.upgradeHint", { protocol: n.protocol })
                                            : undefined
                                    }
                                >
                                    <StatusBadge
                                        size="sm"
                                        status={NODE_VISUAL[state]}
                                        label={t(`nodes.state.${state}`)}
                                    />
                                </span>
                            </TextCell>
                            <TextCell className="font-mono">{n.version || "-"}</TextCell>
                            <TextCell className="tabular-nums" hint={t("nodes.tasksHint")}>
                                {n.running}/{n.capacity}
                            </TextCell>
                            {n.last_heartbeat_at ? <TimeCell at={n.last_heartbeat_at} /> : <TextCell>-</TextCell>}
                            <TimeCell at={n.created_at} />
                            <ActionsCell
                                more={[
                                    {
                                        label: t("graph.view"),
                                        icon: Waypoints,
                                        onSelect: () => router.push(graphHref(undefined, `node:${n.id}`)),
                                    },
                                    ...(n.status === "active"
                                        ? [
                                              {
                                                  label: t("nodes.switchNetwork"),
                                                  icon: ArrowLeftRight,
                                                  onSelect: () => setSwitchingNode(n),
                                              },
                                              {
                                                  label: t("nodes.revoke"),
                                                  icon: Ban,
                                                  danger: true,
                                                  onSelect: () => setPendingRevoke(n),
                                              },
                                          ]
                                        : [
                                              {
                                                  label: t("common.delete"),
                                                  icon: Trash2,
                                                  danger: true,
                                                  onSelect: () => setPendingDelete(n),
                                              },
                                          ]),
                                ]}
                            />
                        </DataRow>
                    );
                })}
            </DataTable>

            <CreateNodeDialog
                open={createOpen}
                onOpenChange={setCreateOpen}
                organizations={organizations}
                onCreated={setCreated}
            />
            <SwitchNodeNetworkDialog
                node={switchingNode}
                organizations={organizations}
                onClose={() => setSwitchingNode(null)}
            />
            <NodeTokenDialog created={created} onClose={() => setCreated(null)} />

            <ConfirmDialog
                open={pendingRevoke !== null}
                onOpenChange={(o) => !o && setPendingRevoke(null)}
                title={t("nodes.revoke.title")}
                confirmText={t("nodes.revoke")}
                onConfirm={async () => {
                    if (!pendingRevoke) return false;
                    const res = await revokeNode(pendingRevoke.id);
                    if (!res.ok) return res.message;
                    toast.success(t("nodes.revokedNotice", { name: pendingRevoke.name }));
                    return undefined;
                }}
            >
                {pendingRevoke ? t("nodes.revoke.desc", { name: pendingRevoke.name }) : null}
            </ConfirmDialog>
            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("nodes.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteNode(pendingDelete.id);
                    return res.ok ? undefined : res.message;
                }}
            >
                {pendingDelete ? t("nodes.delete.desc", { name: pendingDelete.name }) : null}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

function useNodeNetworkOptions(value: string, organizations: Organization[]) {
    const orgByID = React.useMemo(() => new Map(organizations.map((o) => [o.id, o])), [organizations]);
    const { many: _many, ...options } = useNetworkOptions(0, {
        kind: "public,private",
        value,
        toOption: (net) => ({
            ...networkOption(net),
            notes: [
                net.name !== net.key && net.name,
                net.id !== 1 && net.organization_id ? orgByID.get(net.organization_id)?.name : undefined,
            ],
        }),
    });
    return options;
}

function CreateNodeDialog({
    open,
    onOpenChange,
    organizations,
    onCreated,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizations: Organization[];
    onCreated: (created: NodeCreated) => void;
}) {
    const t = useT();
    const [name, setName] = React.useState("");
    const [networkID, setNetworkID] = React.useState("1");
    const [newNetOrgID, setNewNetOrgID] = React.useState(0);
    const inputID = React.useId();
    const netOptions = useNodeNetworkOptions(networkID, organizations);

    React.useEffect(() => {
        if (open) {
            setName("");
            setNetworkID("1");
        }
    }, [open]);

    return (
        <>
            <FormDialog
                open={open}
                onOpenChange={onOpenChange}
                title={t("nodes.create.title")}
                description={t("nodes.create.desc")}
                submitText={t("nodes.create")}
                canSubmit={Boolean(name.trim())}
                onSubmit={async () => {
                    const res = await createNode(name.trim(), Number(networkID) || 1);
                    if (!res.ok) return res.message;
                    if (res.data) onCreated(res.data);
                    return undefined;
                }}
            >
                <Field label={t("nodes.create.name")} htmlFor={inputID} hint={t("nodes.create.nameHint")} required>
                    <Input
                        id={inputID}
                        autoFocus
                        value={name}
                        onChange={(e) => setName(e.target.value)}
                        placeholder="office-scanner"
                        className="font-mono"
                    />
                </Field>
                <Field
                    label={t("nodes.col.network")}
                    hint={
                        organizations.length > 0 ? (
                            <button
                                type="button"
                                onClick={() => setNewNetOrgID(organizations[0].id)}
                                className="text-xs text-foreground underline underline-offset-2"
                            >
                                {t("networks.create")}
                            </button>
                        ) : undefined
                    }
                >
                    <SearchSelect
                        label={t("nodes.col.network")}
                        value={networkID}
                        onChange={setNetworkID}
                        {...netOptions}
                    />
                </Field>
            </FormDialog>

            {newNetOrgID > 0 ? (
                <CreatePrivateNetworkDialog
                    open={newNetOrgID > 0}
                    onOpenChange={(o) => !o && setNewNetOrgID(0)}
                    organizationID={newNetOrgID}
                    onCreated={(net) => setNetworkID(String(net.id))}
                />
            ) : null}
        </>
    );
}

function SwitchNodeNetworkDialog({
    node,
    organizations,
    onClose,
}: {
    node: Node | null;
    organizations: Organization[];
    onClose: () => void;
}) {
    const t = useT();
    const [networkID, setNetworkID] = React.useState("1");
    const netOptions = useNodeNetworkOptions(networkID, organizations);

    React.useEffect(() => {
        if (node) setNetworkID(String(Math.max(node.network_id ?? 1, 1)));
    }, [node]);

    return (
        <FormDialog
            open={node !== null}
            onOpenChange={(o) => !o && onClose()}
            title={t("nodes.switchDialog.title")}
            description={node ? t("nodes.switchDialog.desc", { name: node.name }) : ""}
            submitText={t("common.confirm")}
            canSubmit={Boolean(node && Number(networkID) >= 1)}
            onSubmit={async () => {
                if (!node) return undefined;
                const nextID = Number(networkID) || 1;
                const res = await updateNodeNetwork(node.id, nextID);
                if (!res.ok) return res.message;
                const netKey =
                    netOptions.options.find((o) => o.key === String(nextID))?.label ??
                    netOptions.valueLabel ??
                    "public";
                toast.success(t("nodes.switchedNotice", { name: node.name, network: netKey }));
                return undefined;
            }}
        >
            <Field label={t("nodes.col.network")}>
                <SearchSelect
                    label={t("nodes.col.network")}
                    value={networkID}
                    onChange={setNetworkID}
                    {...netOptions}
                />
            </Field>
        </FormDialog>
    );
}

function NodeTokenDialog({ created, onClose }: { created: NodeCreated | null; onClose: () => void }) {
    const t = useT();
    const inputID = React.useId();
    const token = created?.token ?? "";
    const gateway = window.location.origin;
    const install = nodeInstallCommand(gateway, token);
    return (
        <FormDialog
            open={created !== null}
            onOpenChange={(open) => !open && onClose()}
            title={t("nodes.token.title")}
            description={created?.node.name}
            submitText={t("common.confirm")}
            onSubmit={async () => undefined}
        >
            <p className="text-xs text-warning">{t("nodes.token.once")}</p>
            <Field label={t("nodes.token.label")} htmlFor={inputID}>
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
            <Field label={t("nodes.token.install")} hint={t("nodes.token.installHint")}>
                <CodeBlock value={install} lang="sh" />
            </Field>
        </FormDialog>
    );
}
