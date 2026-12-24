import * as React from "react";

const WIDE = "(min-width: 768px)";

function subscribe(onChange: () => void) {
    const mq = window.matchMedia(WIDE);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
}

export const useWide = () => React.useSyncExternalStore(subscribe, () => window.matchMedia(WIDE).matches);
