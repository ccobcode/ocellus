import * as React from "react";
import { useRouter } from "@/navigation";
import { type RecordKind, recordHref } from "@/ocellus/app/places";

/**
 * 记录只有一个地址：归属组织的记录在组织之外打开时（旧链接，跨组织列表），得知归属后换成组织下的地址。
 * 返回 false 表示正在换，页面据此暂不起带副作用的连接。
 */
export function useRecordAddress(
    kind: RecordKind,
    id: number | string,
    organizationID: number | undefined,
    owner: number | null | undefined,
): boolean {
    const router = useRouter();
    const moving = !organizationID && Boolean(owner);
    React.useEffect(() => {
        if (moving) router.replace(recordHref(kind, id, owner));
    }, [moving, router, kind, id, owner]);
    return !moving;
}
