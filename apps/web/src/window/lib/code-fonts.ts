/** 外观设置可选代码字体列表 (是否安装以 fontInstalled 实测为准). */
export const CODE_FONTS = [
    "SF Mono",
    "Menlo",
    "Monaco",
    "JetBrains Mono",
    "Fira Code",
    "Cascadia Code",
    "Source Code Pro",
    "IBM Plex Mono",
    "Consolas",
    "Courier New",
] as const;

export const isListedCodeFont = (name: string) => (CODE_FONTS as readonly string[]).includes(name);

/** 经 canvas 文本宽度差检测本机字体是否已安装 (document.fonts.check 对未声明 @font-face 的系统字体恒为 true). */
export function fontInstalled(name: string): boolean {
    const ctx = document.createElement("canvas").getContext("2d");
    if (!ctx) return false;
    const sample = "mmmmmmmmmmlli10OOWW@#";
    const width = (font: string) => {
        ctx.font = `72px ${font}`;
        return ctx.measureText(sample).width;
    };
    const family = `"${name.replace(/["\\]/g, "")}"`;
    return ["monospace", "serif"].some((fallback) => width(`${family}, ${fallback}`) !== width(fallback));
}
