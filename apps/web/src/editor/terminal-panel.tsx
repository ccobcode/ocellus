import "@xterm/xterm/css/xterm.css";
import { ChevronDown, Plus, RotateCcw, SquareTerminal, X } from "lucide-react";
import * as React from "react";
import { listItem, listItemAction, listItemOn, Tip, tabCloseFocus, tabFocus } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { forwardsShortcut, KeyHint, matchesShortcut } from "@/keyboard";
import { cn } from "@ocellus/design";
import { useT } from "@/i18n";
import { terminalURL } from "./api";

export function TerminalToggle({
    open,
    onToggle,
    disabled,
}: {
    open: boolean;
    onToggle: () => void;
    disabled?: boolean;
}) {
    const t = useT();
    const name = open ? t("terminal.hide") : t("terminal.show");
    return (
        <Tip
            label={
                <>
                    {name} <KeyHint id="terminal.toggle" />
                </>
            }
        >
            <Button
                variant="ghost"
                size="icon-xs"
                aria-label={name}
                aria-expanded={open}
                disabled={disabled}
                onClick={onToggle}
                className={cn("text-subtle-foreground hover:text-foreground", open && "text-foreground")}
            >
                <SquareTerminal className="size-3.5" />
            </Button>
        </Tip>
    );
}

/** 工作空间底部交互终端: 每个标签维持独立 WebSocket shell, 收起或切换工作空间保持连接. */
export function TerminalPanel({
    workspaceID,
    open,
    onClose,
}: {
    workspaceID: number;
    open: boolean;
    onClose: () => void;
}) {
    const t = useT();
    const [tabs, setTabs] = React.useState<{ id: number; gen: number }[]>([{ id: 1, gen: 0 }]);
    const [active, setActive] = React.useState(1);

    const add = () => {
        const id = Math.max(0, ...tabs.map((t) => t.id)) + 1;
        setTabs((cur) => [...cur, { id, gen: 0 }]);
        setActive(id);
    };
    const close = (id: number) => {
        const i = tabs.findIndex((t) => t.id === id);
        const rest = tabs.filter((t) => t.id !== id);
        setTabs(rest);
        if (!rest.length) {
            setActive(1);
            onClose();
            return;
        }
        if (id === active) setActive(rest[Math.min(i, rest.length - 1)].id);
    };
    const restart = (id: number) => setTabs((cur) => cur.map((t) => (t.id === id ? { ...t, gen: t.gen + 1 } : t)));
    React.useEffect(() => {
        if (open) setTabs((current) => (current.length ? current : [{ id: 1, gen: 0 }]));
    }, [open]);
    // 首帧按收起渲染, 下一帧切换至 open 以触发高度过渡.
    const [shown, setShown] = React.useState(false);
    const panel = React.useRef<HTMLElement>(null);
    React.useEffect(() => {
        // 收起时主动失焦, 避免按键继续落入隐藏终端.
        const focused = document.activeElement;
        if (!open && focused instanceof HTMLElement && panel.current?.contains(focused)) focused.blur();
        const raf = requestAnimationFrame(() => setShown(open));
        return () => cancelAnimationFrame(raf);
    }, [open]);

    return (
        <section
            ref={panel}
            aria-label={t("terminal.label")}
            data-area="terminal"
            data-open={open || undefined}
            className={cn(
                "flex shrink-0 flex-col overflow-hidden bg-background duration-500 ease-spring-soft motion-reduce:transition-none",
                shown
                    ? "h-[38%] min-h-40 border-t border-border transition-[height,min-height]"
                    : "invisible h-0 min-h-0 transition-[height,min-height,visibility]",
            )}
        >
            <div className="flex h-11 shrink-0 items-center gap-1 px-3">
                <div
                    role="tablist"
                    aria-label={t("terminal.tabs")}
                    className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto [scrollbar-width:none]"
                >
                    {tabs.map((tab) => {
                        const on = tab.id === active;
                        return (
                            <div
                                key={tab.id}
                                className={cn(listItem, "group h-8 shrink-0 gap-0.5 pr-1", tabFocus, on && listItemOn)}
                            >
                                <button
                                    type="button"
                                    role="tab"
                                    aria-selected={on}
                                    onClick={() => setActive(tab.id)}
                                    onAuxClick={(e) => e.button === 1 && close(tab.id)}
                                    className="flex min-w-0 items-center gap-2 outline-none"
                                >
                                    <SquareTerminal className="size-4 shrink-0 text-subtle-foreground" />
                                    <span className="truncate">{t("terminal.tab", { id: tab.id })}</span>
                                </button>
                                <button
                                    type="button"
                                    aria-label={t("terminal.close", { id: tab.id })}
                                    onClick={() => close(tab.id)}
                                    className={cn(listItemAction, "size-5", tabCloseFocus)}
                                >
                                    <X className={cn("size-3.5", !on && "opacity-0 group-hover:opacity-100")} />
                                </button>
                            </div>
                        );
                    })}
                </div>
                <Tip label={t("terminal.new")}>
                    <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        muted
                        aria-label={t("terminal.new")}
                        onClick={add}
                    >
                        <Plus />
                    </Button>
                </Tip>
                <Tip label={t("terminal.hide")}>
                    <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        muted
                        aria-label={t("terminal.hide")}
                        onClick={onClose}
                    >
                        <ChevronDown />
                    </Button>
                </Tip>
            </div>
            <div className="relative min-h-0 flex-1">
                {tabs.map((t) => (
                    <XtermView
                        key={`${t.id}:${t.gen}`}
                        workspaceID={workspaceID}
                        active={t.id === active}
                        visible={shown && t.id === active}
                        onRestart={() => restart(t.id)}
                    />
                ))}
            </div>
        </section>
    );
}

const ANSI = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"];

/** 读取 --term-* CSS 变量并经 1x1 canvas 转为 xterm 可识别的 hex 颜色 (底色需不透明以正确计算对比度). */
function themeColors() {
    const css = getComputedStyle(document.documentElement);
    const ctx = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
    const color = (name: string) => {
        const value = css.getPropertyValue(name).trim();
        if (!value || !ctx) return undefined;
        ctx.clearRect(0, 0, 1, 1);
        ctx.fillStyle = value;
        ctx.fillRect(0, 0, 1, 1);
        return `#${Array.from(ctx.getImageData(0, 0, 1, 1).data, (v) => v.toString(16).padStart(2, "0")).join("")}`;
    };
    return {
        ...Object.fromEntries(
            ANSI.flatMap((n) => [
                [n, color(`--term-${n}`)],
                [`bright${n[0].toUpperCase()}${n.slice(1)}`, color(`--term-bright-${n}`)],
            ]),
        ),
        background: color("--term-bg"),
        foreground: color("--term-fg"),
        cursor: color("--term-cursor"),
        cursorAccent: color("--term-bg"),
        selectionBackground: color("--term-selection"),
    };
}

function XtermView({
    workspaceID,
    active,
    visible,
    onRestart,
}: {
    workspaceID: number;
    active: boolean;
    visible: boolean;
    onRestart: () => void;
}) {
    const t = useT();
    const host = React.useRef<HTMLDivElement>(null);
    const fitRef = React.useRef<(() => void) | null>(null);
    const focusRef = React.useRef<(() => void) | null>(null);
    const [ready, setReady] = React.useState(false);
    const [ended, setEnded] = React.useState<string | null>(null);

    React.useEffect(() => {
        let disposed = false;
        let cleanup = () => {};
        void (async () => {
            const [{ Terminal }, { FitAddon }] = await Promise.all([
                import("@xterm/xterm"),
                import("@xterm/addon-fit"),
            ]);
            if (disposed || !host.current) return;
            const typography = () => {
                const css = getComputedStyle(document.documentElement);
                const fontSize = Number.parseFloat(css.getPropertyValue("--text-code")) || 14;
                const lineHeight = Number.parseFloat(css.getPropertyValue("--text-code--line-height")) || 21;
                return {
                    fontSize,
                    lineHeight: lineHeight / fontSize,
                    fontFamily: css.getPropertyValue("--font-mono").trim() || "monospace",
                };
            };
            const term = new Terminal({
                cursorBlink: true,
                ...typography(),
                minimumContrastRatio: 4.5,
                scrollback: 5000,
                theme: themeColors(),
            });
            // 转发全局/工作空间快捷键; 终端独占快捷键 (上下与 ⌘K 清屏) 本地消费.
            term.attachCustomKeyEventHandler((e) => {
                if (forwardsShortcut(e)) return false;
                const up = matchesShortcut(e, "terminal.up");
                const down = !up && matchesShortcut(e, "terminal.down");
                const clear = !up && !down && matchesShortcut(e, "terminal.clear");
                if (!up && !down && !clear) return true;
                if (e.type === "keydown") {
                    e.preventDefault();
                    if (clear) term.clear();
                    else if (up || down) {
                        term.input(`\x1b${term.modes.applicationCursorKeysMode ? "O" : "["}${up ? "A" : "B"}`);
                    }
                }
                return false;
            });
            const fit = new FitAddon();
            term.loadAddon(fit);
            term.open(host.current);
            fit.fit();
            const ws = new WebSocket(terminalURL(workspaceID, term.cols, term.rows), ["ocellus.terminal"]);
            ws.binaryType = "arraybuffer";
            const decoder = new TextDecoder();
            ws.onmessage = (e) =>
                term.write(typeof e.data === "string" ? e.data : decoder.decode(e.data, { stream: true }));
            ws.onclose = (e) => {
                if (disposed) return;
                const why =
                    e.code === 1000
                        ? e.reason
                            ? t("terminal.exitCode", { code: e.reason })
                            : t("terminal.exited")
                        : e.reason || t("terminal.disconnected");
                term.write(`\r\n\x1b[2m[${why}]\x1b[0m\r\n`);
                setEnded(why);
            };
            const send = (m: object) => ws.readyState === WebSocket.OPEN && ws.send(JSON.stringify(m));
            const input = term.onData((data) => send({ type: "input", data }));
            const resized = term.onResize(({ cols, rows }) => send({ type: "resize", cols, rows }));
            fitRef.current = () => {
                try {
                    fit.fit();
                } catch {
                    // 隐藏态无尺寸时跳过.
                }
            };
            focusRef.current = () => term.focus();
            setReady(true);
            // 防抖面板展开动画期间的高频尺寸变化, 避免连续向 shell 发送 resize.
            let settle = 0;
            const ro = new ResizeObserver(() => {
                clearTimeout(settle);
                settle = window.setTimeout(() => fitRef.current?.(), 80);
            });
            ro.observe(host.current);
            const mo = new MutationObserver(() => {
                term.options.theme = themeColors();
                Object.assign(term.options, typography());
                fitRef.current?.();
            });
            mo.observe(document.documentElement, {
                attributes: true,
                attributeFilter: ["data-theme", "data-code-size", "data-code-font", "style"],
            });
            cleanup = () => {
                clearTimeout(settle);
                ro.disconnect();
                mo.disconnect();
                input.dispose();
                resized.dispose();
                ws.close();
                term.dispose();
            };
        })();
        return () => {
            disposed = true;
            fitRef.current = null;
            focusRef.current = null;
            cleanup();
        };
    }, [workspaceID, t]);

    React.useEffect(() => {
        if (!visible || !ready) return;
        const t = requestAnimationFrame(() => {
            fitRef.current?.();
            focusRef.current?.();
        });
        return () => cancelAnimationFrame(t);
    }, [visible, ready]);

    return (
        <div className={cn("absolute inset-0 flex flex-col overflow-hidden bg-(--term-bg)", !active && "invisible")}>
            <div ref={host} className="min-h-0 flex-1 pt-1 pr-3 pb-2 pl-5.5" />
            {ended ? (
                <div className="flex shrink-0 items-center justify-end gap-2 px-3 pb-2 text-xs text-muted-foreground">
                    <Button variant="ghost" size="sm" onClick={onRestart}>
                        <RotateCcw /> {t("terminal.reopen")}
                    </Button>
                </div>
            ) : null}
        </div>
    );
}
