import { Paperclip } from "lucide-react";
import * as React from "react";
import { PATH_DRAG } from "@/editor";
import { useT } from "@/i18n";

/** 拖入聊天区的文件 (待上传) 或文件栏工作空间路径 (直接引用). */
export interface ChatDrop {
    files: File[];
    paths: string[];
}
type AddDrop = (drop: ChatDrop) => void;

const Target = React.createContext<React.RefObject<AddDrop | null> | null>(null);

const carries = (e: React.DragEvent) =>
    e.dataTransfer.types.includes("Files") || e.dataTransfer.types.includes(PATH_DRAG);

/** 注册当前输入框为聊天区拖放接收目标 (accept 为 false 时注销). */
export function useChatDropTarget(add: AddDrop, accept: boolean) {
    const target = React.useContext(Target);
    const latest = React.useRef(add);
    latest.current = add;
    React.useEffect(() => {
        if (!target || !accept) return;
        const fn: AddDrop = (drop) => latest.current(drop);
        target.current = fn;
        return () => {
            if (target.current === fn) target.current = null;
        };
    }, [target, accept]);
}

/** 聊天区整块拖放监听, 已由输入框拦截的事件 (defaultPrevented) 跳过. */
export function useChatDrop() {
    const target = React.useRef<AddDrop | null>(null);
    const [over, setOver] = React.useState(false);
    const depth = React.useRef(0);
    const leave = () => {
        depth.current = 0;
        setOver(false);
    };
    const handlers = {
        onDragEnter: (e: React.DragEvent) => {
            if (!carries(e) || !target.current) return;
            depth.current += 1;
            setOver(true);
        },
        onDragOver: (e: React.DragEvent) => {
            if (!carries(e) || !target.current) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = "copy";
        },
        onDragLeave: (e: React.DragEvent) => {
            if (!carries(e)) return;
            depth.current = Math.max(0, depth.current - 1);
            if (depth.current === 0) setOver(false);
        },
        onDrop: (e: React.DragEvent) => {
            leave();
            const paths = e.dataTransfer.getData(PATH_DRAG).split("\n").filter(Boolean);
            const drop = { files: Array.from(e.dataTransfer.files), paths };
            if (e.defaultPrevented || !target.current || (drop.files.length === 0 && drop.paths.length === 0)) return;
            e.preventDefault();
            target.current(drop);
        },
    };
    return { target, over, handlers };
}

export function ChatDropProvider({
    target,
    children,
}: {
    target: React.RefObject<AddDrop | null>;
    children: React.ReactNode;
}) {
    return <Target.Provider value={target}>{children}</Target.Provider>;
}

export function ChatDropOverlay() {
    const t = useT();
    return (
        <div
            aria-hidden
            className="pointer-events-none absolute inset-2 z-40 flex items-center justify-center rounded-xl border border-dashed border-border-strong bg-background/85 animate-in fade-in-0 duration-100"
        >
            <span className="flex items-center gap-2 text-sm text-muted-foreground">
                <Paperclip className="size-4" />
                {t("composer.dropHint")}
            </span>
        </div>
    );
}
