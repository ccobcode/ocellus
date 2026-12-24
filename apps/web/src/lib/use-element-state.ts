import * as React from "react";

/** 随元素尺寸重读的布尔值（容器是否够宽，内容是否溢出）；尺寸之外的依据以 dep 传入。 */
export function useElementState<E extends HTMLElement>(
    ref: React.RefObject<E | null>,
    read: (el: E) => boolean,
    dep?: unknown,
): boolean {
    const [value, setValue] = React.useState(false);
    const latest = React.useRef(read);
    latest.current = read;
    // biome-ignore lint/correctness/useExhaustiveDependencies: dep 变化时重读
    React.useLayoutEffect(() => {
        const el = ref.current;
        if (!el) return;
        const sync = () => setValue(latest.current(el));
        sync();
        const observer = new ResizeObserver(sync);
        observer.observe(el);
        return () => observer.disconnect();
    }, [ref, dep]);
    return value;
}
