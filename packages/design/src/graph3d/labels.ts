import {
    CanvasTexture,
    LinearFilter,
    Mesh,
    MeshBasicMaterial,
    type Object3D,
    type PerspectiveCamera,
    type PlaneGeometry,
    Vector3,
} from "three";

const MAX_WIDTH = 220;
const HEIGHT = 20;
const PAD_X = 6;
const RADIUS = 4;
const FONT_SIZE = 11;
const BADGE_FONT_SIZE = 10;
const BADGE_PAD_X = 4;
const BADGE_GAP = 4;
const BADGE_HEIGHT = 14;
/** 相邻标签的最小间隔，标签缩小的下限与窄列里至少留给文字的宽度。 */
export const LABEL_MARGIN = 2;
const MIN_SHRINK = 0.75;
const MIN_ROOM = 64;

/** 平面图按行距（屏幕像素）缩小标签：放得下时原样，之后随行距缩到下限，再挤由调用方按重要性取舍。 */
export const labelShrink = (rowPx: number) => Math.max(MIN_SHRINK, Math.min(1, rowPx / (HEIGHT + LABEL_MARGIN)));

/** 标签缩到下限仍逐行放得下的最小行距（屏幕像素）。 */
export const LABEL_ROW_MIN = (HEIGHT + LABEL_MARGIN) * MIN_SHRINK;

/** 标签配色与字体；seq 随主题切换递增以触发重绘。 */
export interface LabelTheme {
    seq: number;
    font: string;
    fg: string;
    muted: string;
    fill: string;
    fillStrong: string;
    live: string;
}

/** 朝向镜头的标签网格；w/h 为屏幕像素尺寸。 */
export interface LabelRecord {
    canvas: HTMLCanvasElement;
    texture: CanvasTexture;
    material: MeshBasicMaterial;
    mesh: Mesh;
    w: number;
    h: number;
    /** 不受 room 限制时的宽度。 */
    natural: number;
    text: string;
    stamp: string;
}

/** 标签内容；badge 默认强调色，quiet 为中性底色。 */
export interface LabelSpec {
    text: string;
    badge?: string;
    quiet?: boolean;
    focused?: boolean;
    hovered?: boolean;
    muted?: boolean;
    lit?: boolean;
    /** 可用宽度，超出部分截断。 */
    room?: number;
}

const camRight = new Vector3();
const outToCamera = new Vector3();
const projected = new Vector3();

let measureCtx: CanvasRenderingContext2D | null = null;
const measure = () => {
    if (!measureCtx && typeof document !== "undefined") measureCtx = document.createElement("canvas").getContext("2d");
    return measureCtx;
};

function truncateText(ctx: CanvasRenderingContext2D, text: string, maxWidth: number) {
    if (!text || maxWidth <= 0) return "";
    if (ctx.measureText(text).width <= maxWidth) return text;
    const ellipsis = "…";
    const ellipsisWidth = ctx.measureText(ellipsis).width;
    if (ellipsisWidth >= maxWidth) return "";
    let lo = 0;
    let hi = text.length;
    while (lo < hi) {
        const mid = Math.ceil((lo + hi) / 2);
        if (ctx.measureText(text.slice(0, mid)).width + ellipsisWidth <= maxWidth) lo = mid;
        else hi = mid - 1;
    }
    return lo > 0 ? `${text.slice(0, lo)}${ellipsis}` : "";
}

export function createLabel(geometry: PlaneGeometry, userData: Record<string, unknown>): LabelRecord {
    const canvas = document.createElement("canvas");
    const texture = new CanvasTexture(canvas);
    texture.minFilter = LinearFilter;
    texture.magFilter = LinearFilter;
    texture.generateMipmaps = false;
    const material = new MeshBasicMaterial({
        map: texture,
        transparent: true,
        alphaTest: 0.02,
        depthTest: true,
        depthWrite: true,
    });
    const mesh = new Mesh(geometry, material);
    mesh.visible = false;
    mesh.frustumCulled = false;
    mesh.userData = userData;
    return { canvas, texture, material, mesh, w: 0, h: HEIGHT, natural: 0, text: "", stamp: "" };
}

export function disposeLabel(root: Object3D, record: LabelRecord | undefined) {
    if (!record) return;
    root.remove(record.mesh);
    record.texture.dispose();
    record.material.dispose();
}

export function paintLabel(record: LabelRecord, spec: LabelSpec, theme: LabelTheme) {
    const {
        text,
        badge = "",
        quiet = false,
        focused = false,
        hovered = false,
        muted = false,
        lit = true,
        room = MAX_WIDTH,
    } = spec;
    record.material.opacity = lit ? 1 : 0.4;
    record.material.depthWrite = lit;
    const dpr = Math.min((typeof window !== "undefined" && window.devicePixelRatio) || 1, 2) * 1.5;
    // 可用宽度按 8px 取档，放得下全文时不计入，避免缩放途中逐帧重绘
    const limit = Math.min(MAX_WIDTH, Math.max(MIN_ROOM, Math.floor(room / 8) * 8));
    const content = `${text}\0${badge}\0${quiet ? 1 : 0}${focused ? 1 : 0}${hovered ? 1 : 0}${muted ? 1 : 0}\0${theme.seq}\0${dpr}`;
    const stamp = `${content}\0${record.text === content && record.natural <= limit ? "" : limit}`;
    if (record.stamp === stamp) return;

    const mctx = measure();
    if (!mctx) return;
    const mainFont = `${focused ? 500 : 400} ${FONT_SIZE}px ${theme.font}`;
    const badgeFont = `600 ${BADGE_FONT_SIZE}px ${theme.font}`;
    let badgeW = 0;
    if (badge) {
        mctx.font = badgeFont;
        badgeW = Math.ceil(mctx.measureText(badge).width) + BADGE_PAD_X * 2;
    }
    mctx.font = mainFont;
    const around = PAD_X * 2 + (badgeW ? BADGE_GAP + badgeW : 0);
    const natural = Math.min(MAX_WIDTH, around + Math.ceil(mctx.measureText(text).width));
    const shown = truncateText(mctx, text, limit - around);
    const textW = Math.ceil(mctx.measureText(shown).width);
    const w = Math.max(16, Math.min(MAX_WIDTH, around + textW));

    const { canvas } = record;
    const pixelW = Math.max(1, Math.ceil(w * dpr));
    const pixelH = Math.max(1, Math.ceil(HEIGHT * dpr));
    if (canvas.width !== pixelW || canvas.height !== pixelH) {
        canvas.width = pixelW;
        canvas.height = pixelH;
        // 尺寸变化时先释放显存纹理，下一帧按新尺寸重新分配
        record.texture.dispose();
    }
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, HEIGHT);
    ctx.beginPath();
    ctx.roundRect(0, 0, w, HEIGHT, RADIUS);
    ctx.fillStyle = focused || hovered ? theme.fillStrong : theme.fill;
    ctx.fill();
    ctx.font = mainFont;
    ctx.textBaseline = "middle";
    ctx.fillStyle = muted && !hovered ? theme.muted : theme.fg;
    ctx.fillText(shown, PAD_X, HEIGHT / 2 + 0.5);
    if (badgeW) {
        const bx = w - PAD_X - badgeW;
        const by = (HEIGHT - BADGE_HEIGHT) / 2;
        ctx.beginPath();
        ctx.roundRect(bx, by, badgeW, BADGE_HEIGHT, 2);
        ctx.fillStyle = quiet ? theme.muted : theme.live;
        if (quiet) ctx.globalAlpha = 0.16;
        ctx.fill();
        ctx.globalAlpha = 1;
        ctx.font = badgeFont;
        ctx.fillStyle = quiet ? theme.fg : "#ffffff";
        ctx.fillText(badge, bx + BADGE_PAD_X, HEIGHT / 2 + 0.5);
    }
    record.w = w;
    record.h = HEIGHT;
    record.natural = natural;
    record.text = content;
    record.stamp = `${content}\0${natural <= limit ? "" : limit}`;
    record.texture.needsUpdate = true;
}

/** 将标签置于锚点深度并按屏幕像素等比缩放；side 为 1（右）/ -1（左）/ 0（居中），视野外隐藏并返回 false。 */
export function placeLabel(
    mesh: Mesh,
    anchor: Vector3,
    anchorRadius: number,
    size: { w: number; h: number },
    camera: PerspectiveCamera,
    viewportW: number,
    viewportH: number,
    side = 1,
) {
    projected.copy(anchor).project(camera);
    const { x, y, z } = projected;
    if (
        !Number.isFinite(z) ||
        z < -1 ||
        z > 1 ||
        Math.abs(x) > 1 + 480 / Math.max(1, viewportW) ||
        Math.abs(y) > 1 + 64 / Math.max(1, viewportH)
    ) {
        mesh.visible = false;
        return false;
    }
    const depth = -projected.copy(anchor).applyMatrix4(camera.matrixWorldInverse).z;
    if (!Number.isFinite(depth) || depth <= camera.near || depth >= camera.far) {
        mesh.visible = false;
        return false;
    }
    const px = (2 * depth * Math.tan((camera.fov * Math.PI) / 360)) / Math.max(1, viewportH);
    const worldW = size.w * px;
    const worldH = size.h * px;
    const gap = Math.max((side > 0 ? 0.7 : 0.6) * worldH, anchorRadius + 4 * px);
    camRight.setFromMatrixColumn(camera.matrixWorld, 0);
    outToCamera.setFromMatrixColumn(camera.matrixWorld, 2);
    mesh.position
        .copy(anchor)
        .addScaledVector(camRight, side * (gap + worldW / 2))
        .addScaledVector(outToCamera, Math.min(2, depth * 0.01));
    mesh.quaternion.copy(camera.quaternion);
    mesh.scale.set(worldW, worldH, 1);
    mesh.visible = true;
    mesh.updateMatrixWorld();
    return true;
}
