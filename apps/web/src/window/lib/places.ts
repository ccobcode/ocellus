import { emitter } from "../../lib/emitter.ts";
/** 窗口内访问历史栈 (⌃- 返回上一处, 含路由与标签位置): 仅存于内存, 同址相邻记录合并. */
export interface Place {
    href: string;
    workspaceID: number;
    tab: string | null;
}

const LIMIT = 100;
const places: Place[] = [];

function currentHref() {
    const query = new URLSearchParams(window.location.search).toString();
    return `${window.location.pathname}${query ? `?${query}` : ""}`;
}

/** 记录当前位置 (忽略已重定向的过期路径; 浏览器后退命中前项时弹出栈顶防堆叠). */
export function notePlace(place: Place) {
    if (place.href !== currentHref()) return;
    const last = places.at(-1);
    if (last?.href === place.href) {
        if (place.tab === null || last.tab === place.tab) return;
        if (last.tab === null) {
            places[places.length - 1] = place;
            return;
        }
    }
    if (place.tab === null && places.length >= 2 && places[places.length - 2].href === place.href) {
        places.pop();
        return;
    }
    places.push(place);
    if (places.length > LIMIT) places.shift();
}

export function forgetTabs(workspaceID: number, tabs: ReadonlySet<string>) {
    for (let i = places.length - 1; i >= 0; i--) {
        const { workspaceID: id, tab } = places[i];
        if (id === workspaceID && tab !== null && tabs.has(tab)) places.splice(i, 1);
    }
}

let wanted: { workspaceID: number; tab: string } | null = null;
const wantedChanged = emitter();

export const hasWantedTab = (workspaceID: number) => wanted?.workspaceID === workspaceID;

export function takeWantedTab(workspaceID: number): string | null {
    if (wanted?.workspaceID !== workspaceID) return null;
    const { tab } = wanted;
    wanted = null;
    return tab;
}

export const onWantedTab = wantedChanged.subscribe;

/** 预约下一次路由切换后激活指定内容标签 (抑制自动退回视图标签). */
export function wantTab(workspaceID: number, tab: string) {
    wanted = { workspaceID, tab };
}

export function goBack(go: (href: string) => void): boolean {
    const here = places.pop();
    while (places.length > 0) {
        const at = places[places.length - 1];
        if (here && at.href === here.href && at.tab === here.tab) {
            places.pop();
            continue;
        }
        wanted = at.tab === null ? null : { workspaceID: at.workspaceID, tab: at.tab };
        if (at.href === currentHref()) wantedChanged.emit();
        else go(at.href);
        return true;
    }
    if (here) places.push(here);
    return false;
}
