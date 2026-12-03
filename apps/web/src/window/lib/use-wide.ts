import * as React from "react";

const WIDE = "(min-width: 768px)";
const RIGHT_REGION = "(min-width: 1024px)";

function useMedia(query: string): boolean {
    const subscribe = React.useCallback(
        (onChange: () => void) => {
            const mq = window.matchMedia(query);
            mq.addEventListener("change", onChange);
            return () => mq.removeEventListener("change", onChange);
        },
        [query],
    );
    return React.useSyncExternalStore(subscribe, () => window.matchMedia(query).matches);
}

export const useWide = () => useMedia(WIDE);

export const useRightRegionWide = () => useMedia(RIGHT_REGION);
