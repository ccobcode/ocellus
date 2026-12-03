import * as React from "react";

/** 弹框打开或目标 key 变化时在渲染期同步重置表单状态 (对齐宿主 FormDialog resetKey). */
export function useResetOnOpen(open, key, reset) {
    const [seen, setSeen] = React.useState({ open: false, key: undefined });
    if (seen.open !== open || (open && seen.key !== key)) {
        setSeen({ open, key });
        if (open) reset();
    }
}
