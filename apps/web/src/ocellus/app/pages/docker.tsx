import {
    ActionsCell,
    Button,
    ConfirmDialog,
    DataRow,
    DataTable,
    Field,
    FilterBar,
    FilterSelect,
    formatBytes,
    FormDialog,
    HeaderAction,
    TimeCell,
    InlineError,
    Input,
    TitleCell,
    LedgerLayout,
    ListEmpty,
    Segmented,
    useLocalList,
    TextCell,
} from "@ocellus/design";
import { Container, Download, HardDrive, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { workspaceHref } from "@/lib/console";
import { containerStatusVisual, StatusBadge } from "@/ocellus/components/status";
import { useT } from "@/i18n";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { pullDockerImage, removeDockerImage, useDocker } from "@/ocellus/lib/client";
import { usePathname, useRouter, useSearchParams } from "@/navigation";
import { useSectionTabs } from "@/ocellus/app/section-tabs";

type DockerTab = "images" | "containers";

function epochISO(sec: number): string | undefined {
    return sec > 0 ? new Date(sec * 1000).toISOString() : undefined;
}

function parseWorkspaceID(names: string[]): number | null {
    for (const raw of names) {
        const m = /(?:ws|workspace)[-_](\d+)\b/i.exec(raw);
        if (m) return Number(m[1]);
    }
    return null;
}

export function DockerPage() {
    const { data: snapshot, loading, error, reload: onReload } = useDocker();
    const t = useT();
    const sections = useSectionTabs("docker");
    const router = useRouter();
    const pathname = usePathname();
    const params = useSearchParams();

    const tab: DockerTab = params.get("tab") === "containers" ? "containers" : "images";
    const [pullOpen, setPullOpen] = React.useState(false);
    const [query, setQuery] = React.useState("");
    const [stateFilter, setStateFilter] = React.useState("");
    const [pendingRemove, setPendingRemove] = React.useState<string | null>(null);

    const selectTab = (next: DockerTab) => {
        if (next === tab) return;
        setQuery("");
        setStateFilter("");
        router.replace(next === "containers" ? `${pathname}?tab=containers` : pathname);
    };

    const st = snapshot?.status;
    const images = snapshot?.images ?? [];
    const containers = snapshot?.containers ?? [];

    const totalImageBytes = React.useMemo(() => images.reduce((sum, img) => sum + img.size, 0), [images]);

    const containerStates = React.useMemo(() => {
        const counts = new Map<string, number>();
        for (const c of containers) {
            if (c.state) counts.set(c.state, (counts.get(c.state) ?? 0) + 1);
        }
        return [...counts.entries()].map(([key, count]) => ({ key, label: key, count }));
    }, [containers]);

    const filteredImages = React.useMemo(() => {
        const q = query.trim().toLowerCase();
        if (!q) return images;
        return images.filter(
            (img) => img.id.toLowerCase().includes(q) || img.repo_tags.some((tag) => tag.toLowerCase().includes(q)),
        );
    }, [images, query]);

    const filteredContainers = React.useMemo(() => {
        const q = query.trim().toLowerCase();
        return containers.filter((ctr) => {
            if (stateFilter && ctr.state !== stateFilter) return false;
            if (!q) return true;
            return (
                ctr.id.toLowerCase().includes(q) ||
                ctr.image.toLowerCase().includes(q) ||
                ctr.status.toLowerCase().includes(q) ||
                ctr.names.some((n) => n.toLowerCase().includes(q))
            );
        });
    }, [containers, query, stateFilter]);

    const imagePage = useLocalList(filteredImages, `images:${query}`);
    const containerPage = useLocalList(filteredContainers, `containers:${query}:${stateFilter}`);

    const initialLoading = loading && !snapshot;

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("docker.title")}
            description={t("docker.subtitle")}
            sections={sections}
            search={
                <FilterBar
                    placeholder={
                        tab === "images" ? t("docker.searchPlaceholder") : t("docker.containers.searchPlaceholder")
                    }
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                    mono
                />
            }
            refresh={{ loading, reload: onReload }}
            create={
                <HeaderAction icon={Download} primary disabled={!st?.available} onClick={() => setPullOpen(true)}>
                    {t("docker.pull")}
                </HeaderAction>
            }
            tabs={
                <Segmented
                    value={tab}
                    onChange={selectTab}
                    ariaLabel={t("docker.title")}
                    options={[
                        {
                            value: "images",
                            label: t("docker.band.images"),
                            icon: HardDrive,
                            count: images.length || undefined,
                        },
                        {
                            value: "containers",
                            label: t("docker.band.containers"),
                            icon: Container,
                            count: containers.length || undefined,
                        },
                    ]}
                />
            }
            filters={
                tab === "images" ? (
                    images.length > 0 ? (
                        <span className="text-xs tabular-nums text-muted-foreground">
                            {t("docker.images.total", { size: formatBytes(totalImageBytes) })}
                        </span>
                    ) : null
                ) : containerStates.length > 0 ? (
                    <FilterSelect
                        label={t("docker.col.status")}
                        value={stateFilter}
                        onChange={setStateFilter}
                        options={containerStates}
                    />
                ) : null
            }
        >
            {error ? <InlineError message={error} onRetry={onReload} /> : null}
            {st && !st.available && st.error ? <InlineError message={st.error} onRetry={onReload} /> : null}

            {tab === "images" ? (
                <DataTable
                    columns={[
                        { key: "tag", header: t("docker.col.tag") },
                        { key: "id", header: t("docker.col.id"), width: 150 },
                        { key: "size", header: t("docker.col.size"), width: 110 },
                        { key: "refs", header: t("docker.col.refs"), width: 110 },
                        { key: "created", header: t("docker.col.created"), width: 130 },
                        { key: "actions", header: t("common.actions"), width: 72, align: "right" },
                    ]}
                    list={{
                        ...imagePage,
                        loading: initialLoading,
                        error: null,
                        reload: onReload,
                    }}
                    empty={
                        query.trim() ? (
                            <ListEmpty kind="filtered" query={query} onClear={() => setQuery("")} />
                        ) : (
                            <ListEmpty
                                kind="never"
                                icon={HardDrive}
                                noun={t("docker.images.noun")}
                                action={
                                    <Button size="sm" disabled={!st?.available} onClick={() => setPullOpen(true)}>
                                        <Download className="size-3.5" />
                                        {t("docker.pull")}
                                    </Button>
                                }
                            />
                        )
                    }
                >
                    {imagePage.items.map((img) => {
                        const primaryTag = img.repo_tags[0] ?? t("docker.untagged");
                        const ref = img.repo_tags[0] ?? img.id;
                        return (
                            <DataRow key={img.id}>
                                <TitleCell
                                    title={<span className="font-mono text-xs">{primaryTag}</span>}
                                    hint={primaryTag}
                                    facts={img.repo_tags.length > 1 ? img.repo_tags.slice(1) : undefined}
                                />
                                <TextCell className="font-mono" hint={img.id}>
                                    {img.id}
                                </TextCell>
                                <TextCell className="tabular-nums">{formatBytes(img.size)}</TextCell>
                                <TextCell className="tabular-nums">{img.containers}</TextCell>
                                <TimeCell at={epochISO(img.created)} />
                                <ActionsCell
                                    more={[
                                        {
                                            label: t("common.delete"),
                                            icon: Trash2,
                                            danger: true,
                                            disabled: img.containers > 0,
                                            onSelect: () => setPendingRemove(ref),
                                        },
                                    ]}
                                />
                            </DataRow>
                        );
                    })}
                </DataTable>
            ) : (
                <DataTable
                    columns={[
                        { key: "container", header: t("docker.col.container") },
                        { key: "image", header: t("docker.col.image"), width: 280 },
                        { key: "status", header: t("docker.col.status"), width: 220 },
                        { key: "created", header: t("docker.col.created"), width: 130 },
                        { key: "actions", header: t("common.actions"), width: 148, align: "right" },
                    ]}
                    list={{
                        ...containerPage,
                        loading: initialLoading,
                        error: null,
                        reload: onReload,
                    }}
                    empty={
                        query.trim() || stateFilter ? (
                            <ListEmpty
                                kind="filtered"
                                query={[query.trim(), stateFilter].filter(Boolean).join(" / ")}
                                onClear={() => {
                                    setQuery("");
                                    setStateFilter("");
                                }}
                            />
                        ) : (
                            <ListEmpty kind="never" icon={Container} noun={t("docker.containers.noun")} />
                        )
                    }
                >
                    {containerPage.items.map((ctr) => {
                        const wsID = parseWorkspaceID(ctr.names);
                        return (
                            <DataRow key={ctr.id}>
                                <TitleCell
                                    title={<span className="font-mono text-xs">{ctr.names[0] ?? ctr.id}</span>}
                                    hint={ctr.names[0] ?? ctr.id}
                                    facts={[ctr.id, wsID ? `#${wsID}` : undefined]}
                                />
                                <TextCell className="font-mono" hint={ctr.image}>
                                    {ctr.image}
                                </TextCell>
                                <TextCell>
                                    <StatusBadge
                                        size="sm"
                                        status={containerStatusVisual(ctr.state)}
                                        label={ctr.status || ctr.state}
                                    />
                                </TextCell>
                                <TimeCell at={epochISO(ctr.created)} />
                                <ActionsCell
                                    primary={
                                        wsID ? { label: t("docker.openOrganization"), href: workspaceHref(wsID) } : null
                                    }
                                />
                            </DataRow>
                        );
                    })}
                </DataTable>
            )}

            <PullImageDialog open={pullOpen} onOpenChange={setPullOpen} />

            <ConfirmDialog
                open={pendingRemove !== null}
                onOpenChange={(o) => !o && setPendingRemove(null)}
                title={t("docker.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingRemove) return false;
                    const res = await removeDockerImage(pendingRemove);
                    if (!res.ok) return res.message;
                    toast.success(t("docker.deletedNotice", { image: pendingRemove }));
                    return undefined;
                }}
            >
                {pendingRemove ? t("docker.delete.desc", { image: pendingRemove }) : null}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

function PullImageDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
    const t = useT();
    const [image, setImage] = React.useState("");
    const inputID = React.useId();

    React.useEffect(() => {
        if (open) setImage("");
    }, [open]);

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("docker.pull.title")}
            description={t("docker.pull.desc")}
            submitText={t("common.confirm")}
            canSubmit={Boolean(image.trim())}
            onSubmit={async () => {
                const ref = image.trim();
                const res = await pullDockerImage(ref);
                if (!res.ok) return res.message;
                toast.success(t("docker.pulledNotice", { image: ref }));
                return undefined;
            }}
        >
            <Field label={t("docker.pull.field")} htmlFor={inputID} required>
                <Input
                    id={inputID}
                    autoFocus
                    value={image}
                    onChange={(e) => setImage(e.target.value)}
                    placeholder={t("docker.pull.placeholder")}
                    className="font-mono"
                />
            </Field>
        </FormDialog>
    );
}
