import * as React from "react";

export function useDebounced<T>(value: T, ms: number): T {
    const [settled, setSettled] = React.useState(value);
    React.useEffect(() => {
        const timer = window.setTimeout(() => setSettled(value), ms);
        return () => window.clearTimeout(timer);
    }, [value, ms]);
    return settled;
}
