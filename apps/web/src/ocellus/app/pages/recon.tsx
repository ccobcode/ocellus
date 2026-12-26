import { SessionName } from "@/agent";
import {
    Band,
    BandAside,
    BandEmpty,
    Button,
    Checkbox,
    ClosedEye,
    cn,
    Field,
    FilterBar,
    FormDialog,
    formatAgo,
    formatSpan,
    formatTimeTZ,
    HeaderAction,
    Input,
    ListEmpty,
    ListLine,
    ListLineFacts,
    ListLineRow,
    LiveEye,
    Segmented,
    StillEye,
    Textarea,
    useNow,
} from "@ocellus/design";
import { searchKeywords } from "@ocellus/design";
import { ChevronRight, CircleStop } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { SelectMark } from "@/components/selection";
import { useT } from "@/i18n";
import { sessionHref } from "@/lib/console";
import { Link } from "@/navigation";
import { organizationSectionIcon } from "@/ocellus/app/section-tabs";
import { HostKindBadge, HostSourceBadge, RelationKindTag } from "@/ocellus/components/status";
import { type HostRegisterItem, type HostRow, registerHosts, type useRecon } from "@/ocellus/lib/client";
import { useDeveloper } from "@/window";

export type Recon = ReturnType<typeof useRecon>;
type FormStatus = NonNullable<Recon["form"]>["status"];

type Kind = "domain" | "ip";
type Filter = "new" | "all" | "exist";

/** 单次批量登记上限（与服务端接口一致）。 */
const BATCH = 500;
const GROUP_ROWS = 50;
const FEED_ROWS = 8;

const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;

/** 提取规范化主机键（去除协议，用户，路径，端口与末尾点并转小写）。 */
function hostOf(target: string): string {
    let s = target
        .trim()
        .toLowerCase()
        .replace(/^[a-z][a-z0-9+.-]*:\/\//, "")
        .replace(/[/?#].*$/, "")
        .replace(/^[^@]*@/, "");
    if (s.startsWith("[")) return s.slice(1, Math.max(1, s.indexOf("]")));
    if (s.split(":").length === 2) s = s.slice(0, s.indexOf(":"));
    return s.replace(/\.$/, "");
}

const kindOf = (host: string): Kind => (IPV4.test(host) || host.includes(":") ? "ip" : "domain");

const sortKey = (c: Candidate) =>
    c.kind === "ip" && IPV4.test(c.host) ? c.host.replace(/\d+/g, (n) => n.padStart(3, "0")) : c.host;

interface Candidate {
    key: string;
    host: string;
    kind: Kind;
    item: HostRegisterItem;
    existingHost?: HostRow;
}

export function ReconAction({ recon, organizationName }: { recon: Recon; organizationName: string }) {
    const t = useT();
    const [open, setOpen] = React.useState(false);
    const running = recon.form?.status === "running";
    const reviewing = Boolean(recon.form) && !running && recon.items.length > 0;
    return (
        <>
            {running ? (
                <HeaderAction icon={CircleStop} data-recon-stop="" onClick={() => void recon.stop()}>
                    {t("recon.running.stop")}
                </HeaderAction>
            ) : reviewing ? null : (
                <HeaderAction
                    icon={organizationSectionIcon("recon")}
                    primary
                    data-recon-start=""
                    onClick={() => setOpen(true)}
                >
                    {t("organization.recon.start")}
                </HeaderAction>
            )}
            <ReconStartDialog open={open} onOpenChange={setOpen} recon={recon} organizationName={organizationName} />
        </>
    );
}

function ReconStartDialog({
    open,
    onOpenChange,
    recon,
    organizationName,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    recon: Recon;
    organizationName: string;
}) {
    const t = useT();
    const [note, setNote] = React.useState("");
    const noteID = React.useId();
    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("organization.recon.start")}
            submitText={t("organization.recon.start")}
            resetKey={open}
            onSubmit={async () => {
                const out = await recon.start(note.trim());
                // 已有运行中的侦察（409）时直接关闭对话框以展示该侦察
                if (!out.ok && out.code !== 409) return out.message;
                setNote("");
                return undefined;
            }}
        >
            <p data-recon-dialog="" className="text-sm leading-relaxed text-muted-foreground">
                {t("organization.recon.desc", { organization: organizationName })}
            </p>
            <Field
                label={t("organization.recon.note")}
                htmlFor={noteID}
                hint={t("organization.recon.noteHint")}
                right={t("organization.recon.noteOptional")}
            >
                <Textarea
                    id={noteID}
                    rows={3}
                    value={note}
                    onChange={(e) => setNote(e.target.value)}
                    placeholder={t("organization.recon.notePlaceholder")}
                />
            </Field>
        </FormDialog>
    );
}

const LEAD = "flex w-4 shrink-0 items-center justify-center";

function ReconEye({ status }: { status?: FormStatus }) {
    if (status === "running") return <LiveEye size={16} />;
    if (status === "done") return <StillEye size={16} className="text-subtle-foreground" />;
    if (status === "failed") return <StillEye size={16} className="text-danger" />;
    return <ClosedEye className="size-4" />;
}

function ReconStatus({ status, title, note }: { status?: FormStatus; title: string; note?: string }) {
    return (
        <div role="status" data-recon-status="" className="flex min-h-10 min-w-0 items-center gap-3">
            <span className={LEAD}>
                <ReconEye status={status} />
            </span>
            <span className="flex min-w-0 flex-col">
                <span
                    className={cn(
                        "text-sm text-pretty",
                        status === "running" ? "text-foreground" : "text-muted-foreground",
                    )}
                >
                    {title}
                </span>
                {note ? <span className="text-xs text-muted-foreground select-text">{note}</span> : null}
            </span>
        </div>
    );
}

/** 组织侦察区段：依状态展示空闲，收集中实时流或待审阅登记表，提交后归档回到空闲。 */
export function ReconBand({
    organizationID,
    organizationName,
    recon,
    hosts,
}: {
    organizationID: number;
    organizationName: string;
    recon: Recon;
    hosts: HostRow[];
}) {
    const t = useT();
    const developer = useDeveloper();
    const now = useNow(1000);
    const form = recon.form;
    const items = recon.items;
    const status = form?.status;
    const running = status === "running";
    const reviewing = Boolean(form) && !running && items.length > 0;
    const elapsed = form
        ? formatSpan(Math.max(0, (form.ended_at ? Date.parse(form.ended_at) : now) - Date.parse(form.created_at)))
        : "";
    const endedAt = form?.ended_at ?? form?.created_at ?? "";

    const aside = !form ? null : running ? (
        <BandAside className="inline-flex items-baseline gap-2.5">
            <span>{t("recon.aside.found", { count: items.length })}</span>
            <span>{t("recon.aside.elapsed", { elapsed })}</span>
        </BandAside>
    ) : (
        <BandAside className="inline-flex items-baseline gap-2.5">
            <span title={formatTimeTZ(endedAt)}>{formatAgo(t, endedAt, now)}</span>
            <span>{t("recon.aside.took", { elapsed })}</span>
        </BandAside>
    );
    const actions =
        form && developer ? (
            <Link
                href={sessionHref(form.session_id, organizationID)}
                className="focus-ring max-w-64 truncate rounded-xs text-xs text-subtle-foreground hover:text-foreground"
            >
                <SessionName id={form.session_id} />
            </Link>
        ) : undefined;
    const note =
        status === "running"
            ? t("recon.running.sub")
            : status === "failed"
              ? form?.error
                  ? t("recon.failedNote", { error: form.error })
                  : t("recon.failed")
              : status === "stopped"
                ? t("recon.stopped")
                : undefined;
    const title = !form
        ? t("recon.idle")
        : running
          ? t("recon.running.title")
          : reviewing
            ? t("recon.review.lead", { count: items.length, organization: organizationName })
            : t("recon.empty");

    return (
        <Band title={t("recon.title")} aside={aside} actions={actions}>
            <div
                data-recon={!form ? "idle" : reviewing ? "review" : (status ?? "idle")}
                data-recon-found={running ? items.length : undefined}
                className="contents"
            >
                {recon.loading && !form ? (
                    <BandEmpty loading />
                ) : (
                    <ReconStatus status={status} title={title} note={note} />
                )}
                {running ? <ReconRunning items={items} /> : null}
                {form && reviewing ? (
                    <ReconReview
                        key={form.session_id}
                        organizationID={organizationID}
                        items={items}
                        hosts={hosts}
                        onDone={async () => {
                            await recon.archive();
                        }}
                    />
                ) : null}
            </div>
        </Band>
    );
}

function TargetLine({ item, muted }: { item: HostRegisterItem; muted?: boolean }) {
    return (
        <span className={cn("flex min-w-0 items-center gap-2.5", muted && "opacity-50")}>
            <code className="min-w-0 truncate font-mono text-xs text-foreground">{item.target}</code>
            {item.origin_of ? (
                <span className="flex min-w-0 shrink items-center gap-1.5">
                    <RelationKindTag kind="origin" />
                    <span className="min-w-0 truncate font-mono text-xs text-muted-foreground">{item.origin_of}</span>
                </span>
            ) : null}
        </span>
    );
}

function ReconRunning({ items }: { items: HostRegisterItem[] }) {
    const t = useT();
    const latest = items.slice(-FEED_ROWS).reverse();
    const earlier = items.length - latest.length;
    return (
        <div className="flex min-w-0 flex-col gap-3">
            {latest.length > 0 ? (
                <ListLine topBorder>
                    {latest.map((item, i) => (
                        <ListLineRow
                            key={item.target}
                            data-recon-row=""
                            triggerClassName="py-2"
                            lead={
                                <span aria-hidden className={LEAD}>
                                    <span
                                        className={cn(
                                            "size-1.5 rounded-full",
                                            i === 0 ? "animate-pulse bg-live" : "bg-border-strong",
                                        )}
                                    />
                                </span>
                            }
                            body={
                                <span className="flex min-w-0 flex-1 items-center gap-3">
                                    <HostKindBadge kind={kindOf(hostOf(item.target))} even />
                                    <span className="flex min-w-0 flex-1 flex-col gap-0.5 @3xl:flex-row @3xl:items-baseline @3xl:gap-4">
                                        <span className="min-w-0 @3xl:w-2/5 @3xl:shrink-0">
                                            <TargetLine item={item} />
                                        </span>
                                        <span className="min-w-0 truncate text-xs text-muted-foreground">
                                            {item.remark}
                                        </span>
                                    </span>
                                </span>
                            }
                        />
                    ))}
                </ListLine>
            ) : null}
            {earlier > 0 ? (
                <span className="pl-7 text-xs text-muted-foreground">
                    {t("recon.running.earlier", { count: earlier })}
                </span>
            ) : null}
        </div>
    );
}

/** 侦察结果审阅表：按域名/IP 分组排序，已存在主机禁用勾选，新主机默认全选并分批提交登记。 */
function ReconReview({
    organizationID,
    items,
    hosts,
    onDone,
}: {
    organizationID: number;
    items: HostRegisterItem[];
    hosts: HostRow[];
    onDone: () => Promise<void>;
}) {
    const t = useT();
    const [filter, setFilter] = React.useState<Filter>("all");
    const [query, setQuery] = React.useState("");
    const [unpicked, setUnpicked] = React.useState<ReadonlySet<string>>(() => new Set());
    const [remarks, setRemarks] = React.useState<ReadonlyMap<string, string>>(() => new Map());
    const [errors, setErrors] = React.useState<ReadonlyMap<string, string>>(() => new Map());
    const [registered, setRegistered] = React.useState<ReadonlySet<string>>(() => new Set());
    const [open, setOpen] = React.useState<string | null>(null);
    const [shown, setShown] = React.useState<Record<Kind, number>>({ domain: GROUP_ROWS, ip: GROUP_ROWS });
    const [busy, setBusy] = React.useState(false);

    const candidates = React.useMemo(() => {
        const byHost = new Map(hosts.map((h) => [h.key, h]));
        return items.map((item): Candidate => {
            const host = hostOf(item.target);
            return { key: item.target, host, kind: kindOf(host), item, existingHost: byHost.get(host) };
        });
    }, [items, hosts]);
    const exists = (c: Candidate) => Boolean(c.existingHost) || registered.has(c.key);
    const picked = (c: Candidate) => !exists(c) && !unpicked.has(c.key);
    const matched = new Set(searchKeywords(candidates, query, (c) => [c.host, c.item.origin_of ?? ""]));
    const visible = (c: Candidate) =>
        (filter === "new" ? !exists(c) : filter === "exist" ? exists(c) : true) && matched.has(c);

    const existCount = candidates.filter(exists).length;
    const chosen = candidates.filter(picked);
    const chosenDomains = chosen.filter((c) => c.kind === "domain").length;
    const setPicked = (list: Candidate[], on: boolean) =>
        setUnpicked((prev) => {
            const next = new Set(prev);
            for (const c of list) {
                if (on) next.delete(c.key);
                else next.add(c.key);
            }
            return next;
        });

    const groups = (["domain", "ip"] as const)
        .map((kind) => {
            const all = candidates.filter((c) => c.kind === kind);
            const rows = all.filter(visible).sort((a, b) => sortKey(a).localeCompare(sortKey(b)));
            return { kind, all, rows };
        })
        .filter((g) => g.rows.length > 0);
    const visibleNew = groups.flatMap((g) => g.rows.filter((c) => !exists(c)));

    const submit = async () => {
        setBusy(true);
        const next = new Map<string, string>();
        const done = new Set<string>();
        let fresh = 0;
        let already = 0;
        const warnings: string[] = [];
        let failed: string | null = null;
        for (let i = 0; i < chosen.length && !failed; i += BATCH) {
            const batch = chosen.slice(i, i + BATCH);
            const res = await registerHosts(
                organizationID,
                batch.map((c) => ({
                    target: c.item.target,
                    origin_of: c.item.origin_of,
                    remark: (remarks.get(c.key) ?? c.item.remark ?? "").trim() || undefined,
                })),
            );
            if (!res.ok) {
                failed = res.message;
                break;
            }
            res.data?.items.forEach((r, j) => {
                const c = batch[j];
                if (!c) return;
                if (r.error) {
                    next.set(c.key, r.error);
                    return;
                }
                done.add(c.key);
                if (r.already_registered) already++;
                else fresh++;
                if (r.warning) warnings.push(r.warning);
            });
        }
        setBusy(false);
        setErrors(next);
        setRegistered((prev) => new Set([...prev, ...done]));
        for (const w of warnings) toast.warning(w);
        if (failed) {
            toast.error(failed);
            return;
        }
        if (next.size > 0) {
            toast.error(t("recon.partial", { count: fresh + already, failed: next.size }));
            return;
        }
        toast.success(
            already > 0
                ? t("recon.doneWithExisting", { count: fresh, existing: already })
                : t("recon.done", { count: fresh }),
        );
        await onDone();
    };

    return (
        <div data-recon-review="" className="flex min-w-0 flex-col">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-2 pb-3">
                <Segmented<Filter>
                    ariaLabel={t("recon.filter.label")}
                    value={filter}
                    onChange={setFilter}
                    options={[
                        { value: "new", label: t("recon.filter.new"), count: candidates.length - existCount },
                        { value: "all", label: t("recon.filter.all"), count: candidates.length },
                        { value: "exist", label: t("recon.filter.exist"), count: existCount },
                    ]}
                />
                <FilterBar
                    mono
                    placeholder={t("recon.search")}
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                />
                <span className="ml-auto flex items-center gap-3.5 text-xs">
                    <button
                        type="button"
                        className="focus-ring cursor-pointer rounded-xs text-foreground hover:underline"
                        onClick={() => setPicked(visibleNew, true)}
                    >
                        {t("recon.selectAll")}
                    </button>
                    <button
                        type="button"
                        className="focus-ring cursor-pointer rounded-xs text-foreground hover:underline"
                        onClick={() => setPicked(visibleNew, false)}
                    >
                        {t("recon.selectNone")}
                    </button>
                </span>
            </div>

            {groups.length === 0 ? (
                <ListEmpty
                    size="line"
                    kind="filtered"
                    query={query.trim() || undefined}
                    onClear={() => {
                        setQuery("");
                        setFilter("all");
                    }}
                />
            ) : (
                groups.map((g) => {
                    const pickable = g.rows.filter((c) => !exists(c));
                    const on = pickable.filter(picked).length;
                    const exist = g.all.filter(exists).length;
                    const label = t(`hosts.kind.${g.kind}`);
                    const rows = g.rows.slice(0, shown[g.kind]);
                    const rest = g.rows.length - rows.length;
                    return (
                        <section key={g.kind} data-recon-group={g.kind} className="flex min-w-0 flex-col">
                            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-border-subtle pt-4 pb-2">
                                <Checkbox
                                    aria-label={t("recon.group.toggle", { group: label })}
                                    disabled={pickable.length === 0}
                                    checked={on === 0 ? false : on === pickable.length ? true : "indeterminate"}
                                    onCheckedChange={() => setPicked(pickable, on !== pickable.length)}
                                />
                                <span className="text-sm font-medium">{label}</span>
                                <ListLineFacts
                                    inline
                                    className="tabular-nums"
                                    facts={[
                                        t("recon.group.total", { count: g.all.length }),
                                        g.all.length > exist && t("recon.group.fresh", { count: g.all.length - exist }),
                                        exist > 0 && t("recon.group.existing", { count: exist }),
                                    ]}
                                />
                                <span className="ml-auto text-xs tabular-nums text-muted-foreground">
                                    {t("recon.group.selected", { count: g.all.filter(picked).length })}
                                </span>
                            </div>
                            <ListLine>
                                {rows.map((c) => (
                                    <CandidateRow
                                        key={c.key}
                                        candidate={c}
                                        exists={exists(c)}
                                        picked={picked(c)}
                                        remark={remarks.get(c.key) ?? c.item.remark ?? ""}
                                        error={errors.get(c.key)}
                                        open={open === c.key}
                                        onToggle={() => setPicked([c], !picked(c))}
                                        onOpen={() => setOpen(open === c.key ? null : c.key)}
                                        onRemark={(v) => setRemarks((prev) => new Map(prev).set(c.key, v))}
                                    />
                                ))}
                            </ListLine>
                            {rest > 0 ? (
                                <button
                                    type="button"
                                    data-recon-more=""
                                    className="focus-ring flex min-h-10 cursor-pointer items-center rounded-md pl-7 text-left text-xs text-foreground hover:bg-fill"
                                    onClick={() =>
                                        setShown((prev) => ({ ...prev, [g.kind]: prev[g.kind] + GROUP_ROWS }))
                                    }
                                >
                                    {rest > GROUP_ROWS
                                        ? t("recon.moreOf", { count: GROUP_ROWS, rest })
                                        : t("recon.more", { count: rest })}
                                </button>
                            ) : null}
                        </section>
                    );
                })
            )}

            <div
                data-recon-foot=""
                className="sticky bottom-(--sheet) z-[3] mt-3 flex flex-wrap items-center gap-x-4 gap-y-2 border-t border-border bg-background py-3"
            >
                {chosen.length > 0 ? (
                    <span className="flex items-center gap-1.5 text-xs tabular-nums text-muted-foreground">
                        {t("recon.foot.selected")}
                        <ListLineFacts
                            inline
                            className="tabular-nums"
                            facts={[
                                chosenDomains > 0 && t("hosts.readout.domains", { count: chosenDomains }),
                                chosen.length > chosenDomains &&
                                    t("hosts.readout.ips", { count: chosen.length - chosenDomains }),
                            ]}
                        />
                    </span>
                ) : null}
                <span className="flex-1" />
                <Button size="sm" variant="ghost" className="text-xs" disabled={busy} onClick={() => void onDone()}>
                    {t("recon.foot.discard")}
                </Button>
                <span className="ml-auto flex items-center gap-4">
                    <span className="text-xs text-muted-foreground">{t("recon.foot.surveyed")}</span>
                    <Button
                        size="sm"
                        className="text-xs"
                        busy={busy}
                        disabled={chosen.length === 0}
                        onClick={() => void submit()}
                    >
                        {chosen.length > 0 ? t("recon.foot.submit", { count: chosen.length }) : t("recon.foot.pick")}
                    </Button>
                </span>
            </div>
        </div>
    );
}

function CandidateRow({
    candidate: c,
    exists,
    picked,
    remark,
    error,
    open,
    onToggle,
    onOpen,
    onRemark,
}: {
    candidate: Candidate;
    exists: boolean;
    picked: boolean;
    remark: string;
    error?: string;
    open: boolean;
    onToggle: () => void;
    onOpen: () => void;
    onRemark: (value: string) => void;
}) {
    const t = useT();
    const remarkID = React.useId();
    const source = c.existingHost?.membership?.source ?? "registered";
    const sources = c.existingHost?.membership?.sources.join(", ") ?? "";
    const body = (
        <span className="flex min-w-0 flex-1 flex-col gap-0.5 @3xl:flex-row @3xl:items-baseline @3xl:gap-4">
            <span className="min-w-0 @3xl:w-2/5 @3xl:shrink-0">
                <TargetLine item={c.item} muted={exists} />
            </span>
            {exists ? (
                <span className="flex min-w-0 items-center gap-1.5">
                    <HostSourceBadge source={source} even />
                    {sources ? (
                        <span className="min-w-0 truncate font-mono text-2xs text-muted-foreground">{sources}</span>
                    ) : null}
                </span>
            ) : (
                <span className="flex min-w-0 flex-col">
                    <span className="min-w-0 truncate text-xs text-muted-foreground">{remark}</span>
                    {error ? <span className="min-w-0 truncate text-xs text-danger">{error}</span> : null}
                </span>
            )}
        </span>
    );
    if (exists) {
        return (
            <ListLineRow
                data-recon-row=""
                data-recon-exists=""
                triggerClassName="py-2"
                lead={<SelectMark picked={false} className="opacity-40" />}
                body={body}
                hint={t("recon.row.registered", { host: c.host })}
            />
        );
    }
    // 默认全选，仅通过行首勾选标记状态而不铺选底色
    return (
        <ListLineRow
            data-recon-row=""
            data-recon-picked={picked ? "" : undefined}
            className="[&>[data-list-line-head]:not(:hover)]:bg-transparent"
            triggerClassName="py-2"
            selected={picked}
            onSelect={onToggle}
            selectLabel={t("recon.row.select", { host: c.item.target })}
            open={open}
            chevron={false}
            lead={<SelectMark picked={picked} />}
            body={body}
            meta={
                <button
                    type="button"
                    aria-label={t("recon.row.edit", { host: c.item.target })}
                    aria-expanded={open}
                    onClick={(e) => {
                        e.preventDefault();
                        e.stopPropagation();
                        onOpen();
                    }}
                    className="focus-ring flex size-6 cursor-pointer items-center justify-center rounded-md text-subtle-foreground hover:bg-fill-strong hover:text-foreground"
                >
                    <ChevronRight className={cn("size-3.5 transition-transform", open && "rotate-90")} />
                </button>
            }
        >
            <div className="flex max-w-xl flex-col gap-1.5 pl-7">
                <label htmlFor={remarkID} className="text-xs font-medium text-muted-foreground">
                    {t("recon.row.remark")}
                </label>
                <Input id={remarkID} value={remark} onChange={(e) => onRemark(e.target.value)} />
            </div>
        </ListLineRow>
    );
}
