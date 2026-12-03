import * as React from "react";

interface Clock {
    now: number;
    subscribe: (notify: () => void) => () => void;
    snapshot: () => number;
}

const clocks = new Map<number, Clock>();

function clockOf(ms: number): Clock {
    const known = clocks.get(ms);
    if (known) return known;
    const listeners = new Set<() => void>();
    let timer = 0;
    const clock: Clock = {
        now: Date.now(),
        subscribe(notify) {
            listeners.add(notify);
            if (listeners.size === 1) {
                clock.now = Date.now();
                timer = window.setInterval(() => {
                    clock.now = Date.now();
                    for (const listener of listeners) listener();
                }, ms);
            }
            return () => {
                listeners.delete(notify);
                if (listeners.size === 0) window.clearInterval(timer);
            };
        },
        snapshot: () => clock.now,
    };
    clocks.set(ms, clock);
    return clock;
}

export function useNow(ms = 60_000): number {
    const clock = clockOf(ms);
    return React.useSyncExternalStore(clock.subscribe, clock.snapshot);
}
