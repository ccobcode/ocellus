import {
    Button,
    DialogPane,
    Field,
    FormDialog,
    InlineError,
    Input,
    SearchSelect,
    SkeletonLines,
} from "@ocellus/design";
import { ArrowLeftRight, ArrowRight, Server } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { NetworkKeyTag } from "@/ocellus/components/status";
import {
    createNetwork,
    mergeNetworks,
    type Network,
    networkOption,
    useNetworkMergePreview,
    useNetworkOptions,
} from "@/ocellus/lib/client";
import { WorkspaceSelect } from "@/window/workspace-filter";

function slugPreview(name: string, slug: string): string {
    const raw = (slug.trim() || name.trim())
        .toLowerCase()
        .replace(/^private:/, "")
        .replace(/[^a-z0-9._-]+/g, "-")
        .replace(/^-+|-+$/g, "");
    return raw ? `private:${raw.slice(0, 63)}` : "private:corp-lan";
}

/** 新建隔离私网弹窗; organizationID 为 0 时在表单内选择归属组织. */
export function CreatePrivateNetworkDialog({
    open,
    onOpenChange,
    organizationID,
    defaultOrganizationID = 0,
    onCreated,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
    defaultOrganizationID?: number;
    onCreated?: (net: Network) => void;
}) {
    const t = useT();
    const [orgID, setOrgID] = React.useState("");
    const [name, setName] = React.useState("");
    const [slug, setSlug] = React.useState("");
    const [cidr, setCidr] = React.useState("");
    const [remark, setRemark] = React.useState("");

    const nameID = React.useId();
    const slugID = React.useId();
    const cidrID = React.useId();
    const remarkID = React.useId();

    React.useEffect(() => {
        if (!open) return;
        setOrgID(defaultOrganizationID > 0 ? String(defaultOrganizationID) : "");
        setName("");
        setSlug("");
        setCidr("");
        setRemark("");
    }, [open, defaultOrganizationID]);

    const previewKey = slugPreview(name, slug);
    const ownerID = organizationID || Number(orgID) || 0;

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("networks.createDialog.title")}
            description={t("networks.createDialog.desc")}
            submitText={t("networks.create")}
            canSubmit={Boolean(ownerID > 0 && name.trim())}
            onSubmit={async () => {
                const res = await createNetwork({
                    organization_id: ownerID,
                    name: name.trim(),
                    slug: slug.trim() || undefined,
                    cidr: cidr.trim() || undefined,
                    remark: remark.trim() || undefined,
                });
                if (!res.ok) return res.message;
                toast.success(t("networks.createdNotice", { key: res.data?.key ?? previewKey }));
                if (res.data) onCreated?.(res.data);
                return undefined;
            }}
        >
            {organizationID ? null : (
                <Field label={t("networks.col.organization")} required>
                    <WorkspaceSelect label={t("networks.col.organization")} value={orgID} onChange={setOrgID} />
                </Field>
            )}
            <Field label={t("networks.field.name")} htmlFor={nameID} required>
                <Input
                    id={nameID}
                    autoFocus
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="Prod VPC East"
                />
            </Field>
            <div className="grid grid-cols-2 gap-3">
                <Field
                    label={t("networks.field.slug")}
                    htmlFor={slugID}
                    hint={t("networks.field.keyPreview", { key: previewKey })}
                >
                    <Input
                        id={slugID}
                        className="font-mono"
                        value={slug}
                        onChange={(e) => setSlug(e.target.value)}
                        placeholder="prod-vpc-east"
                    />
                </Field>
                <Field label="CIDR" htmlFor={cidrID}>
                    <Input
                        id={cidrID}
                        className="font-mono"
                        value={cidr}
                        onChange={(e) => setCidr(e.target.value)}
                        placeholder="10.20.0.0/16"
                    />
                </Field>
            </div>
            <Field label={t("hosts.form.remark")} htmlFor={remarkID}>
                <Input id={remarkID} value={remark} onChange={(e) => setRemark(e.target.value)} />
            </Field>
        </FormDialog>
    );
}

/** 归并同一组织下两个私网平面的向导弹窗. */
export function MergeNetworksDialog({
    open,
    onOpenChange,
    organizationID,
    privateNetworks,
    initialSourceID = 0,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
    privateNetworks: Network[];
    initialSourceID?: number;
}) {
    const t = useT();
    const [sourceID, setSourceID] = React.useState("");
    const [targetID, setTargetID] = React.useState("");
    const toOption = (n: Network) => ({ ...networkOption(n), notes: [`${t("networks.col.hosts")} ${n.hosts}`] });
    const { many: _sourceMany, ...sourceOptions } = useNetworkOptions(organizationID, {
        kind: "private",
        value: sourceID,
        toOption,
        enabled: open,
    });
    const { many: _targetMany, ...targetOptions } = useNetworkOptions(organizationID, {
        kind: "private",
        value: targetID,
        toOption,
        enabled: open,
    });

    React.useEffect(() => {
        if (!open) return;
        const lanFirst = privateNetworks.find((n) => n.key.startsWith("lan:"));
        const defaultSrc =
            (initialSourceID > 1 && privateNetworks.find((n) => n.id === initialSourceID)) ||
            lanFirst ||
            privateNetworks[0];
        const defaultDst =
            privateNetworks.find((n) => n.id !== defaultSrc?.id && !n.key.startsWith("lan:")) ||
            privateNetworks.find((n) => n.id !== defaultSrc?.id);
        setSourceID(defaultSrc ? String(defaultSrc.id) : "");
        setTargetID(defaultDst ? String(defaultDst.id) : "");
    }, [open, privateNetworks, initialSourceID]);

    const srcNum = Number(sourceID) || 0;
    const dstNum = Number(targetID) || 0;
    const previewRes = useNetworkMergePreview(open ? srcNum : 0, open ? dstNum : 0);
    const preview = previewRes.data;

    const swap = () => {
        setSourceID(targetID);
        setTargetID(sourceID);
    };

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("networks.merge.title")}
            description={t("networks.merge.dialogDesc")}
            submitText={t("networks.merge.confirm")}
            canSubmit={srcNum > 1 && dstNum > 1 && srcNum !== dstNum && !previewRes.loading}
            onSubmit={async () => {
                const res = await mergeNetworks(srcNum, dstNum);
                if (!res.ok) return res.message;
                toast.success(t("networks.mergedNotice"));
                return undefined;
            }}
        >
            <div className="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] items-end gap-2">
                <Field label={t("networks.merge.source")}>
                    <SearchSelect
                        label={t("networks.merge.source")}
                        placeholder={t("networks.merge.source")}
                        value={sourceID}
                        onChange={setSourceID}
                        {...sourceOptions}
                    />
                </Field>
                <Button
                    type="button"
                    variant="outline"
                    size="icon-sm"
                    aria-label={t("networks.merge.swap")}
                    title={t("networks.merge.swap")}
                    onClick={swap}
                >
                    <ArrowLeftRight className="size-3.5" />
                </Button>
                <Field label={t("networks.merge.target")}>
                    <SearchSelect
                        label={t("networks.merge.target")}
                        placeholder={t("networks.merge.target")}
                        value={targetID}
                        onChange={setTargetID}
                        {...targetOptions}
                        options={targetOptions.options.filter((o) => o.key !== sourceID)}
                    />
                </Field>
            </div>

            <DialogPane className="h-64" placeholder={t("networks.merge.previewIdle")}>
                {!(srcNum > 1 && dstNum > 1 && srcNum !== dstNum) ? null : previewRes.loading && !preview ? (
                    <SkeletonLines lines={3} />
                ) : previewRes.error ? (
                    <InlineError message={previewRes.error} onRetry={previewRes.reload} />
                ) : preview ? (
                    <div data-merge-preview="" className="flex flex-col gap-2.5">
                        <div className="flex flex-wrap items-center gap-2 font-medium text-foreground">
                            <NetworkKeyTag networkKey={preview.source.key} kind="private" />
                            <ArrowRight className="size-3.5 text-muted-foreground" aria-hidden />
                            <NetworkKeyTag networkKey={preview.target.key} kind="private" />
                        </div>

                        <dl className="grid grid-cols-[9rem_minmax(0,1fr)] gap-x-3 gap-y-1">
                            <dt className="text-muted-foreground">{t("networks.merge.directMove")}</dt>
                            <dd className="tabular-nums text-foreground">{preview.direct_move_count}</dd>
                            <dt className="text-muted-foreground">{t("networks.merge.conflicts")}</dt>
                            <dd className="tabular-nums text-foreground">{preview.conflicts.length}</dd>
                            <dt className="text-muted-foreground">{t("networks.merge.reboundResources")}</dt>
                            <dd className="tabular-nums text-foreground">{preview.resources_rebound}</dd>
                        </dl>

                        {preview.rewrite_examples.length > 0 ? (
                            <div className="flex flex-col gap-1 border-t border-border-subtle pt-2">
                                <span className="text-muted-foreground">{t("networks.merge.rewritePreview")}</span>
                                {preview.rewrite_examples.map((rw) => (
                                    <div key={rw.from} className="truncate font-mono text-2xs text-foreground">
                                        {rw.from} {"->"} {rw.to}
                                    </div>
                                ))}
                            </div>
                        ) : null}

                        {preview.conflicts.length > 0 ? (
                            <div className="flex flex-col gap-1 border-t border-border-subtle pt-2">
                                <span className="text-warning">{t("networks.merge.conflictHint")}</span>
                                {preview.conflicts.slice(0, 5).map((cf) => (
                                    <div
                                        key={cf.source_host_id}
                                        className="flex items-center justify-between gap-2 font-mono text-2xs"
                                    >
                                        <span className="text-foreground">{cf.address}</span>
                                        <span className="text-muted-foreground">
                                            <Server className="mr-1 inline size-3" aria-hidden />
                                            {cf.source_assets} + {cf.target_assets}
                                        </span>
                                    </div>
                                ))}
                            </div>
                        ) : null}
                    </div>
                ) : null}
            </DialogPane>
        </FormDialog>
    );
}
