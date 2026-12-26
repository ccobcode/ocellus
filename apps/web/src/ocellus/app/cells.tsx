import { cellLink, CountBadge, cn, TableCell } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { useWorkspaceName } from "@/agent";
import { Link } from "@/navigation";
import { type OrganizationSection, organizationHref } from "@/ocellus/app/places";

/** 台账的组织列：链接至对应组织的指定分区（默认概览），无组织时显示短横线。 */
export function OrganizationCell({
    id,
    name,
    tab,
    others = [],
}: {
    id?: number | null;
    name?: string;
    tab?: OrganizationSection;
    /** 多组织归属时其余组织名，计入 +N 并在悬浮中列出。 */
    others?: string[];
}) {
    const label = useWorkspaceName(id ?? 0, name);
    return (
        <TableCell className="max-w-0">
            {id ? (
                <span className="flex min-w-0 items-center gap-1.5" title={[label, ...others].join("\n")}>
                    <Link
                        data-organization-cell=""
                        href={organizationHref(id, tab)}
                        className={cn("block min-w-0 truncate text-xs", cellLink)}
                    >
                        {label}
                    </Link>
                    {others.length > 0 ? <CountBadge size="sm">+{others.length}</CountBadge> : null}
                </span>
            ) : (
                <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>
            )}
        </TableCell>
    );
}
