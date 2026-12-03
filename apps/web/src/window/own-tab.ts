import { isMac } from "@/lib/os";

/** 经全局 click 捕获/冒泡同步判定当前打开是否为普通点击 (独立标签), 修饰键点击与非点击触发归副栏. */
let ownTab = false;
window.addEventListener(
    "click",
    (e) => {
        ownTab = !(isMac() ? e.metaKey : e.ctrlKey);
    },
    true,
);
window.addEventListener("click", () => {
    ownTab = false;
});
export const wantsOwnTab = () => ownTab;
