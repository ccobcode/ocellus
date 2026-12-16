/** 一次只取接口一页的名单被截断时的说明: 页面列出的是全部里的前一部分. */
export function CapNotice({ children }: { children: React.ReactNode }) {
    return (
        <p role="status" data-cap-notice="" className="text-xs text-muted-foreground">
            {children}
        </p>
    );
}
