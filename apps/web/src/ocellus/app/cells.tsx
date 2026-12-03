import { cn, TableCell, textLink } from "@ocellus/design";
import { Link } from "@/navigation";
import { type OrganizationTab, organizationHref } from "@/ocellus/app/places";

/** 台账的组织列: 链接至对应组织的指定分区 (默认概览), 无组织时显示短横线. */
export function OrganizationCell({
    id,
    name,
    tab = "overview",
}: {
    id?: number | null;
    name?: string;
    tab?: OrganizationTab;
}) {
    const label = name ?? `#${id}`;
    return (
        <TableCell className="max-w-0">
            {id ? (
                <Link
                    data-organization-cell=""
                    href={organizationHref(id, tab)}
                    title={label}
                    className={cn("block truncate text-xs", textLink)}
                >
                    {label}
                </Link>
            ) : (
                <span className="text-xs text-muted-foreground">-</span>
            )}
        </TableCell>
    );
}
