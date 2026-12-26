import { PageLoading } from "@ocellus/design";
import * as React from "react";
import { settingsPages } from "@/app/settings/pages";
import SettingsLayout from "@/app/settings/settings-layout";
import { usePathname, useRouter } from "@/navigation";
import { NotificationChannelsBand } from "@/ocellus/components/notification-channels-band";
import { settingsPageOf, settingsSections } from "@/window/sidebar/sidebar-items";
import { PageMissing } from "./missing";

/** 排在运行时设置页内容之前的 Ocellus 分区。 */
const LEADS: Record<string, React.ComponentType> = { notifications: NotificationChannelsBand };

const SLUG = /^\/settings\/([^/]+)\/?$/;

/** 设置页（/settings/<分区>）；/settings 落到第一个分区。 */
export function SettingsPage() {
    const pathname = usePathname();
    const router = useRouter();
    const bare = pathname === "/settings" || pathname === "/settings/";
    React.useEffect(() => {
        if (bare) router.replace(settingsSections[0].url);
    }, [bare, router]);
    if (bare) return <PageLoading />;
    const page = settingsPageOf(pathname);
    const slug = SLUG.exec(pathname)?.[1] ?? "";
    const Page = settingsPages[slug];
    const Lead = LEADS[slug];
    if (!page || !Page) return <PageMissing />;
    return (
        <React.Suspense fallback={<PageLoading />}>
            <SettingsLayout page={page}>
                {Lead ? <Lead /> : null}
                <Page />
            </SettingsLayout>
        </React.Suspense>
    );
}
