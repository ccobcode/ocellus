import { Cable, OctagonX, Plus, RotateCw, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { CategoryTag, initialTile, type Status, StatusBadge } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import { InlineError, ListEmpty } from "@ocellus/design";
import { ListLine, ListLineFacts, ListLineRow } from "@ocellus/design";
import { CardRowsSkeleton } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { Alert, AlertDescription, AlertTitle } from "@ocellus/design";
import { Button, HeaderAction } from "@ocellus/design";
import { Input } from "@ocellus/design";
import { SwitchField } from "@ocellus/design";
import { Textarea } from "@ocellus/design";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n";
import type { AgentMcpServer, McpState, McpTransport } from "@/agent/lib/types";
import { deleteMcpServer, reconnectMcpServer, saveMcpServer, useMcpServers } from "@/agent/lib/client";
import { cn, isHttpUrl } from "@ocellus/design";
import { SettingsHead } from "../settings-head";
import { SettingsActions } from "../settings-layout";

const TRANSPORTS: { value: McpTransport; label: string }[] = [
    { value: "stdio", label: "stdio" },
    { value: "http", label: "Streamable HTTP" },
    { value: "sse", label: "SSE" },
];

const STATE: Record<McpState, { label: MessageKey; status: Status }> = {
    connected: { label: "settings.mcp.connected", status: "done" },
    connecting: { label: "settings.mcp.connecting", status: "run" },
    failed: { label: "settings.mcp.failed", status: "fail" },
    disabled: { label: "settings.mcp.disabled", status: "stop" },
};

const NEW: AgentMcpServer = {
    id: 0,
    name: "",
    transport: "stdio",
    command: "",
    args: [],
    url: "",
    timeout: 0,
    enabled: true,
    env_names: [],
    header_names: [],
    state: "disabled",
    tools: [],
    created_at: "",
    updated_at: "",
};

const NAME_RE = /^[A-Za-z0-9_-]{1,32}$/;
const field = "mt-1.5 w-full";
const mono = "font-mono text-xs";
const hint = "mt-1.5 block text-xs font-normal text-subtle-foreground";

export default function McpServersPage() {
    const t = useT();
    const servers = useMcpServers();
    const [adding, setAdding] = React.useState(false);
    const list = servers.data ?? [];
    const { reload } = servers;

    return (
        <section>
            <SettingsActions
                refresh={servers}
                create={
                    <HeaderAction icon={Plus} primary disabled={adding} onClick={() => setAdding(true)}>
                        {t("settings.mcp.add")}
                    </HeaderAction>
                }
            />
            <SettingsHead title={t("settings.mcp.title")} note={t("settings.mcp.note")} />

            <div className="mt-4">
                {servers.loading && !servers.data ? (
                    <CardRowsSkeleton rows={2} avatar />
                ) : adding || list.length > 0 ? (
                    <ListLine as="div" topBorder>
                        {adding ? <ServerCard server={NEW} isNew onClose={() => setAdding(false)} /> : null}
                        {list.map((s) => (
                            <ServerCard key={`${s.id}:${s.updated_at}`} server={s} />
                        ))}
                    </ListLine>
                ) : null}
                {servers.error && !servers.data ? (
                    <ListEmpty kind="error" message={servers.error} onRetry={reload} />
                ) : servers.error ? (
                    <InlineError message={servers.error} onRetry={reload} className="py-3" />
                ) : null}
                {servers.data && !list.length && !adding ? (
                    <ListEmpty kind="never" icon={Cable} noun={t("settings.mcp.nouns")} />
                ) : null}
            </div>
        </section>
    );
}

/** 凭据输入: 已存值仅回传键名, 留空保留原值, 填写整体替换. */
function SecretField({
    label,
    names,
    value,
    clearing,
    placeholder,
    onChange,
    onClear,
}: {
    label: string;
    names: string[];
    value: string;
    clearing: boolean;
    placeholder: string;
    onChange: (v: string) => void;
    onClear: (clear: boolean) => void;
}) {
    const t = useT();
    return (
        <div className="text-sm font-medium sm:col-span-2">
            <span className="flex items-center gap-2">
                {label}
                {names.length > 0 && !value ? (
                    <button
                        type="button"
                        className="rounded-sm text-xs font-normal text-muted-foreground transition-colors hover:text-foreground focus-ring"
                        onClick={() => onClear(!clearing)}
                    >
                        {clearing ? t("settings.mcp.undoClear") : t("settings.mcp.clear")}
                    </button>
                ) : null}
            </span>
            <Textarea
                aria-label={label}
                className={cn(field, mono, "min-h-14")}
                value={value}
                onChange={(e) => onChange(e.target.value)}
                placeholder={names.length ? t("settings.mcp.configured", { names: names.join(", ") }) : placeholder}
                spellCheck={false}
                autoComplete="off"
            />
            <span className={hint}>{clearing ? t("settings.mcp.clearNote") : t("settings.mcp.secretNote")}</span>
        </div>
    );
}

function ServerCard({ server: s, isNew, onClose }: { server: AgentMcpServer; isNew?: boolean; onClose?: () => void }) {
    const t = useT();
    const [open, setOpen] = React.useState(Boolean(isNew));
    const [name, setName] = React.useState(s.name);
    const [transport, setTransport] = React.useState<McpTransport>(s.transport);
    const [command, setCommand] = React.useState(s.command);
    const [args, setArgs] = React.useState(s.args.join("\n"));
    const [url, setUrl] = React.useState(s.url);
    const [env, setEnv] = React.useState("");
    const [headers, setHeaders] = React.useState("");
    const [clearEnv, setClearEnv] = React.useState(false);
    const [clearHeaders, setClearHeaders] = React.useState(false);
    const [timeout, setTimeoutSec] = React.useState(s.timeout ? String(s.timeout) : "");
    const [enabled, setEnabled] = React.useState(s.enabled);
    const [saving, setSaving] = React.useState(false);
    const [reconnecting, setReconnecting] = React.useState(false);
    const [deleting, setDeleting] = React.useState(false);
    const [error, setError] = React.useState("");

    const stdio = transport === "stdio";
    const nameError = name.trim() && !NAME_RE.test(name.trim()) ? t("settings.mcp.badName") : "";
    const urlError = !stdio && url.trim() && !isHttpUrl(url.trim()) ? t("settings.mcp.badUrl") : "";
    const ready = NAME_RE.test(name.trim()) && (stdio ? command.trim() : url.trim()) && !urlError;
    const st = STATE[s.state] ?? STATE.disabled;

    const save = async () => {
        setSaving(true);
        setError("");
        const secret = (text: string, clear: boolean) => (text.trim() ? text : clear ? "" : undefined);
        const res = await saveMcpServer(isNew ? 0 : s.id, {
            name: name.trim(),
            transport,
            command: command.trim(),
            args: args.split("\n").filter((a) => a.trim()),
            url: url.trim(),
            env: stdio ? secret(env, clearEnv) : undefined,
            headers: stdio ? undefined : secret(headers, clearHeaders),
            timeout: Number(timeout) || 0,
            enabled,
        });
        setSaving(false);
        if (!res.ok) {
            setError(res.message);
            return;
        }
        const saved = res.data;
        if (saved?.state === "failed") toast.error(t("settings.mcp.savedNotConnected", { name: saved.name }));
        onClose?.();
    };

    const reconnect = async () => {
        setReconnecting(true);
        const res = await reconnectMcpServer(s.id);
        setReconnecting(false);
        if (!res.ok) toast.error(res.message);
    };

    const remove = async () => {
        const res = await deleteMcpServer(s.id);
        if (!res.ok) return res.message;
    };

    return (
        <>
            <ListLineRow
                as="div"
                open={open}
                onOpenChange={setOpen}
                lead={<span className={initialTile}>{(name || "?")[0].toUpperCase()}</span>}
                title={<span className="block truncate">{name || t("settings.mcp.new")}</span>}
                sub={
                    <ListLineFacts
                        facts={[
                            !isNew && s.state === "connected"
                                ? t("settings.mcp.toolCount", { count: s.tools.length })
                                : "",
                            stdio ? command : url,
                        ]}
                    />
                }
                meta={
                    isNew ? (
                        <CategoryTag icon={Cable}>{TRANSPORTS.find((tr) => tr.value === transport)?.label}</CategoryTag>
                    ) : (
                        <StatusBadge size="sm" status={st.status} label={t(st.label)} />
                    )
                }
                contentClassName="pt-1 pb-4"
            >
                {!isNew && s.state === "failed" && s.error ? (
                    <Alert variant="destructive" className="mb-4">
                        <OctagonX />
                        <AlertTitle>{t("settings.mcp.failedRetry")}</AlertTitle>
                        <AlertDescription>
                            <pre className="max-h-48 overflow-auto font-mono text-xs whitespace-pre-wrap select-text">
                                {s.error}
                            </pre>
                        </AlertDescription>
                    </Alert>
                ) : null}

                <div className="grid gap-4 sm:grid-cols-2">
                    <div className="text-sm font-medium">
                        <span>{t("settings.mcp.name")}</span>
                        <Input
                            aria-label={t("settings.mcp.name")}
                            className={cn(field, mono)}
                            value={name}
                            onChange={(e) => setName(e.target.value)}
                            placeholder={t("settings.mcp.namePlaceholder")}
                            aria-invalid={Boolean(nameError)}
                        />
                        <span className={hint}>
                            {nameError ||
                                t("settings.mcp.toolNames", { name: name.trim() || t("settings.mcp.nameToken") })}
                        </span>
                    </div>
                    <div className="text-sm font-medium">
                        <span className="block">{t("settings.mcp.transport")}</span>
                        <Segmented
                            className="mt-1.5 flex"
                            value={transport}
                            onChange={setTransport}
                            ariaLabel={t("settings.mcp.transport")}
                            options={TRANSPORTS}
                        />
                    </div>

                    {stdio ? (
                        <>
                            <div className="text-sm font-medium">
                                <span>{t("settings.mcp.command")}</span>
                                <Input
                                    aria-label={t("settings.mcp.command")}
                                    className={cn(field, mono)}
                                    value={command}
                                    onChange={(e) => setCommand(e.target.value)}
                                    placeholder={t("settings.mcp.commandPlaceholder")}
                                />
                                <span className={hint}>{t("settings.mcp.commandHint")}</span>
                            </div>
                            <div className="text-sm font-medium">
                                <span>{t("settings.mcp.args")}</span>
                                <Textarea
                                    aria-label={t("settings.mcp.args")}
                                    className={cn(field, mono, "min-h-14")}
                                    value={args}
                                    onChange={(e) => setArgs(e.target.value)}
                                    placeholder={t("settings.mcp.argsPlaceholder")}
                                    spellCheck={false}
                                />
                            </div>
                            <SecretField
                                label={t("settings.mcp.env")}
                                names={s.env_names}
                                value={env}
                                clearing={clearEnv}
                                placeholder={t("settings.mcp.envPlaceholder")}
                                onChange={setEnv}
                                onClear={setClearEnv}
                            />
                        </>
                    ) : (
                        <>
                            <div className="text-sm font-medium sm:col-span-2">
                                <span>{t("settings.mcp.url")}</span>
                                <Input
                                    aria-label={t("settings.mcp.url")}
                                    className={cn(field, mono)}
                                    value={url}
                                    onChange={(e) => setUrl(e.target.value)}
                                    placeholder={
                                        transport === "sse" ? t("settings.mcp.sseUrl") : t("settings.mcp.httpUrl")
                                    }
                                    aria-invalid={Boolean(urlError)}
                                />
                                {urlError ? <span className={hint}>{urlError}</span> : null}
                            </div>
                            <SecretField
                                label={t("settings.mcp.headers")}
                                names={s.header_names}
                                value={headers}
                                clearing={clearHeaders}
                                placeholder={t("settings.mcp.headersPlaceholder")}
                                onChange={setHeaders}
                                onClear={setClearHeaders}
                            />
                        </>
                    )}

                    <div className="text-sm font-medium">
                        <span className="block">{t("settings.mcp.timeoutLabel")}</span>
                        <Input
                            aria-label={t("settings.mcp.timeout")}
                            className={field}
                            type="number"
                            min={0}
                            value={timeout}
                            onChange={(e) => setTimeoutSec(e.target.value)}
                            placeholder={t("settings.mcp.timeoutPlaceholder")}
                        />
                    </div>
                    <SwitchField label={t("settings.mcp.enabled")} checked={enabled} onCheckedChange={setEnabled} />
                </div>

                {!isNew && s.tools.length > 0 ? (
                    <div className="mt-5">
                        <div className="mb-2 text-sm font-medium">
                            {t("settings.mcp.tools", { count: s.tools.length })}
                        </div>
                        <ul className="flex max-h-72 flex-col gap-1 overflow-y-auto select-text">
                            {s.tools.map((tool) => (
                                <li key={tool.name} className="flex min-w-0 items-baseline gap-2">
                                    <code className="max-w-full shrink-0 truncate font-mono text-xs">{tool.name}</code>
                                    <span
                                        className="min-w-0 truncate text-xs text-muted-foreground"
                                        title={tool.description}
                                    >
                                        {tool.description}
                                    </span>
                                </li>
                            ))}
                        </ul>
                    </div>
                ) : null}

                {error ? (
                    <Alert variant="destructive" className="mt-4">
                        <OctagonX />
                        <AlertTitle>{error}</AlertTitle>
                    </Alert>
                ) : null}

                <div className="mt-4 flex items-center gap-2">
                    {isNew ? (
                        <Button variant="ghost" size="sm" className="-ml-2.5" onClick={onClose}>
                            {t("settings.mcp.cancel")}
                        </Button>
                    ) : (
                        <Button
                            variant="ghost"
                            size="sm"
                            className="-ml-2.5 text-danger hover:bg-danger-subtle hover:text-danger"
                            onClick={() => setDeleting(true)}
                        >
                            <Trash2 /> {t("settings.mcp.delete")}
                        </Button>
                    )}
                    <div className="ml-auto flex items-center gap-2">
                        {!isNew && s.enabled ? (
                            <Button
                                size="sm"
                                variant="secondary"
                                busy={reconnecting}
                                disabled={reconnecting}
                                onClick={() => void reconnect()}
                            >
                                <RotateCw /> {t("settings.mcp.reconnect")}
                            </Button>
                        ) : null}
                        <Button size="sm" busy={saving} disabled={saving || !ready} onClick={() => void save()}>
                            {isNew ? t("settings.mcp.create") : t("settings.mcp.save")}
                        </Button>
                    </div>
                </div>
            </ListLineRow>

            <ConfirmDialog
                open={deleting}
                onOpenChange={setDeleting}
                title={t("settings.mcp.deleteTitle", { name: s.name })}
                confirmText={t("settings.mcp.delete")}
                onConfirm={remove}
            >
                {t("settings.mcp.deleteBody")}
            </ConfirmDialog>
        </>
    );
}
