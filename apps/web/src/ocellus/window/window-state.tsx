import * as React from "react";

interface WindowStateContextValue {
    mobileNavOpen: boolean;
    setMobileNavOpen: React.Dispatch<React.SetStateAction<boolean>>;
    username: string;
    onLogout?: () => void;
}

const WindowStateContext = React.createContext<WindowStateContextValue | null>(null);
const MobileNavContext = React.createContext<(() => void) | null>(null);

export function MobileNavProvider({ onOpen, children }: { onOpen: () => void; children: React.ReactNode }) {
    return <MobileNavContext.Provider value={onOpen}>{children}</MobileNavContext.Provider>;
}

export function WindowStateProvider({
    username = "",
    onLogout,
    children,
}: {
    username?: string;
    onLogout?: () => void;
    children: React.ReactNode;
}) {
    const [mobileNavOpen, setMobileNavOpen] = React.useState(false);
    const openMobileNav = React.useCallback(() => setMobileNavOpen(true), []);

    const value = React.useMemo(
        () => ({ mobileNavOpen, setMobileNavOpen, username, onLogout }),
        [mobileNavOpen, username, onLogout],
    );
    return (
        <WindowStateContext.Provider value={value}>
            <MobileNavContext.Provider value={openMobileNav}>{children}</MobileNavContext.Provider>
        </WindowStateContext.Provider>
    );
}

export function useWindowState() {
    const ctx = React.useContext(WindowStateContext);
    if (!ctx) throw new Error("useWindowState must be used inside WindowStateProvider");
    return ctx;
}

export function useMobileNavOpen(): (() => void) | null {
    return React.useContext(MobileNavContext);
}
