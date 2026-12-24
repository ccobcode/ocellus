import { PageLoading } from "@ocellus/design";
import * as React from "react";
import { settingsPages } from "@/app/settings/pages";
import SettingsLayout from "@/app/settings/settings-layout";
import { usePathname, useRouter } from "@/navigation";
import { settingsPageOf, settingsSections } from "@/window/sidebar/sidebar-items";
import { PageMissing } from "./missing";

const SLUG = /^\/settings\/([^/]+)\/?$/;

/** 设置页（/settings/<分区>）；/settings 落到第一个分区。 */
export function SettingsPage() {
    const pathname = usePathname();
    const router = useRouter();
    const bare = pathname === "/settings" || pathname === "/settings/";
    React.useEffect(() => {
        if (bare) router.replace(settingsSections[0].items[0].url);
    }, [bare, router]);
    if (bare) return <PageLoading />;
    const page = settingsPageOf(pathname);
    const Page = settingsPages[SLUG.exec(pathname)?.[1] ?? ""];
    if (!page || !Page) return <PageMissing />;
    return (
        <React.Suspense fallback={<PageLoading />}>
            <SettingsLayout page={page}>
                <Page />
            </SettingsLayout>
        </React.Suspense>
    );
}
