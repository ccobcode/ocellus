export function emitter<T = void>() {
    const listeners = new Set<(value: T) => void>();
    return {
        subscribe(listener: (value: T) => void) {
            listeners.add(listener);
            return () => {
                listeners.delete(listener);
            };
        },
        emit(value: T) {
            for (const listener of listeners) listener(value);
        },
    };
}
