// 按需出帧的 three.js 关系图场景，视觉映射与仿真参数由 GraphConfig 驱动。
import {
    AmbientLight,
    Box3,
    BoxGeometry,
    BufferAttribute,
    BufferGeometry,
    CapsuleGeometry,
    Color,
    ColorManagement,
    ConeGeometry,
    CylinderGeometry,
    DirectionalLight,
    DodecahedronGeometry,
    DynamicDrawUsage,
    EdgesGeometry,
    Group,
    IcosahedronGeometry,
    InstancedMesh,
    type Intersection,
    LineBasicMaterial,
    LineDashedMaterial,
    LineSegments,
    LinearSRGBColorSpace,
    Matrix4,
    Mesh,
    MeshBasicMaterial,
    OctahedronGeometry,
    PerspectiveCamera,
    PlaneGeometry,
    Quaternion,
    Raycaster,
    Scene,
    TetrahedronGeometry,
    TorusGeometry,
    Vector2,
    Vector3,
    WebGLRenderer,
} from "three";
import {
    createLabel,
    disposeLabel,
    LABEL_MARGIN,
    LABEL_ROW_MIN,
    type LabelRecord,
    type LabelTheme,
    labelShrink,
    paintLabel,
    placeLabel,
} from "./labels.js";
import { type BatchItem, NodeBatches } from "./node-batches.js";
import { type PhysicsConfig, nodeRadius } from "./physics.js";
import { PhysicsClient } from "./physics-client.js";

// 关闭色彩管理以直用主题 token 原值，光照强度相应乘以 π 匹配无换算管线
ColorManagement.enabled = false;

/** three 几何体名及构造参数，隔离调用方对 three 的依赖。 */
export type GraphShape =
    | readonly ["box", number, number, number]
    | readonly ["capsule", number, number, number, number]
    | readonly ["cylinder", number, number, number, number]
    | readonly ["dodecahedron" | "icosahedron" | "octahedron" | "tetrahedron", number, number]
    | readonly ["torus", number, number, number, number];

/** 关系图配置：仿真参数，形状/缩放/色调映射与镜头交互选项；planar 模式下交互为平移。 */
export interface GraphConfig extends PhysicsConfig {
    shapes: Record<string, GraphShape>;
    fallbackShape: string;
    scale?: Record<string, number>;
    /** 色调名到 CSS 变量名的映射。 */
    tones: Record<string, string>;
    /** 聚焦节点时框入点亮链路的最大世界半径；缺省仅框节点本身。 */
    focusReach?: number;
    /** 平面图正视视角（无斜角）。 */
    headOn?: boolean;
    /** 常驻标签上限（焦点，悬停，点亮与新节点另计），默认 40。 */
    labelBudget?: number;
    /** 平面图的行距（世界单位）：缩小时标签随行距变小，镜头最远退到标签仍能逐行放下为止。 */
    labelRow?: number;
    /** 配合 fixed 禁用自动缓动与自动跟镜，镜头仅响应显式取景与用户交互。 */
    still?: boolean;
    /** aria 为画布标签，fresh 为新节点徽标文案。 */
    text: { aria: string; fresh?: string };
}

/** 场景节点；x/y/z 为初始坐标，badge 在 fresh 状态被新节点徽标覆盖。 */
export interface GraphNode {
    key: string;
    kind: string;
    title: string;
    tone: string;
    solid: boolean;
    badge?: string;
    x: number;
    y: number;
    z: number;
    id?: string | number;
    lane?: string | number;
}

/** 有向实线；平面图给出 elbow 时按 x = elbow 绘制三段折线。 */
export interface GraphLink {
    id: string;
    source: string;
    target: string;
    label?: string;
    elbow?: number;
}

export interface GraphPhysicsLink {
    source: string;
    target: string;
    rel: string;
}

/** 收起分组在锚点左侧的展开环。 */
export interface GraphStub {
    lane: string;
    anchor: string;
    label: string;
    x: number;
    y: number;
    z: number;
}

/** 视图高亮状态；lit 为 null 全亮，edges 为 null 按两端皆亮判定，refs 为虚线列表。 */
export interface GraphView {
    focus: string | null;
    lit: Set<string> | null;
    edges: Set<string> | null;
    refs: readonly (readonly [string, string])[];
}

/** 画布四边浮层遮挡像素。 */
export interface GraphInsets {
    top: number;
    right: number;
    bottom: number;
    left: number;
}

export interface GraphCallbacks {
    onSelect: (key: string | null) => void;
    /** 平面图取景避让的浮层边距。 */
    insets?: () => GraphInsets;
    onOpen: (key: string) => void;
    onStub?: (lane: string) => void;
    onError?: () => void;
}

export interface GraphSnapshot {
    orbit: Orbit;
    framing: Framing | null;
    positions: Map<string, { x: number; y: number; z: number }>;
    pinned: string[];
}

interface Orbit {
    theta: number;
    phi: number;
    r: number;
    target: Vector3;
}
/** 跟镜目标；key 为 null 表示全图，distance 记录用户缩放距离。 */
interface Framing {
    key: string | null;
    distance?: number;
}

interface Item extends BatchItem {
    label: LabelRecord;
    data: GraphNode;
}

interface StubItem {
    mesh: Mesh;
    label: LabelRecord;
    data: GraphStub;
}

/** 线段端点：节点网格或虚拟点（自环/折线拐点）。 */
type End = Mesh | { position: Vector3; isObject3D?: false; geometry: BufferGeometry; scale: Vector3 };

interface EdgeBatch {
    capacity: number;
    line: LineSegments;
    positions: BufferAttribute;
    distances: BufferAttribute | null;
    arrows: InstancedMesh;
    pairs: [End, End][];
    arrowPairs: [End, End][];
}

interface Drag {
    x: number;
    y: number;
    pan: boolean;
    button: number;
    pointerId: number;
    moved: number;
    node: string | null;
}

interface Anim {
    t0: number;
    duration: number;
    from: Vector3;
    to: Vector3;
    r0: number;
    r1: number;
    theta0: number;
    theta1: number;
    phi0: number;
    phi1: number;
}

type Hit = { key: string } | { stub: string; anchor?: string };

const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v));
const reduceMotion = () => window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
const LABEL_BUDGET = 40;
/** 边标签距终点的回退距离（世界单位）。 */
const LINK_LABEL_BACK = 110;
/** 终点箭头尺寸；gap 使箭尖停在节点表面外侧。 */
const ARROW = { radius: 3, length: 9, gap: 10 };
const UP = new Vector3(0, 1, 0);
const PLANAR_VIEW = { theta: 0.16, phi: Math.PI / 2 - 0.24 };
const HEAD_ON_VIEW = { theta: 0, phi: Math.PI / 2 };
const ONE = new Vector3(1, 1, 1);
/** 折线拐点虚拟尺寸，避免影响箭头起点半径计算。 */
const CORNER = new Vector3(0.001, 0.001, 0.001);

function geometryOf([name, ...args]: GraphShape): BufferGeometry {
    const [a, b, c, d] = args as number[];
    switch (name) {
        case "box":
            return new BoxGeometry(a, b, c);
        case "capsule":
            return new CapsuleGeometry(a, b, c, d);
        case "cylinder":
            return new CylinderGeometry(a, b, c, d);
        case "dodecahedron":
            return new DodecahedronGeometry(a, b);
        case "icosahedron":
            return new IcosahedronGeometry(a, b);
        case "octahedron":
            return new OctahedronGeometry(a, b);
        case "tetrahedron":
            return new TetrahedronGeometry(a, b);
        case "torus":
            return new TorusGeometry(a, b, c, d);
    }
}

export class GraphScene {
    /** true 为旋转拖动，false 为平移；planar 模式固定平移。 */
    rotateDrag = true;
    readonly physics: PhysicsClient;
    private readonly host: HTMLElement;
    private readonly config: GraphConfig;
    private readonly callbacks: GraphCallbacks;
    private readonly renderer: WebGLRenderer;
    private readonly canvas: HTMLCanvasElement;
    private readonly scene = new Scene();
    private readonly camera = new PerspectiveCamera(36, 1, 1, 60000);
    private readonly root = new Group();
    private readonly geo: Map<string, BufferGeometry>;
    private readonly stubGeo = new TorusGeometry(18, 2.4, 6, 36);
    private readonly labelGeo = new PlaneGeometry(1, 1);
    private readonly pickMaterial = new MeshBasicMaterial();
    private readonly arrowGeo = new ConeGeometry(ARROW.radius, ARROW.length, 12).translate(0, -ARROW.length / 2, 0);
    private readonly arrowRay = new Raycaster();
    private readonly arrowHits: Intersection[] = [];
    private readonly ray = new Raycaster();
    private readonly pointer = new Vector2();
    private readonly tmp = new Vector3();
    private readonly nodeBatches: NodeBatches;
    private readonly edgeBatches = new Map<string, EdgeBatch>();
    private readonly items = new Map<string, Item>();
    private stubs: StubItem[] = [];
    private links: GraphLink[] = [];
    private readonly linkLabels = new Map<string, LabelRecord>();
    private pickMeshes: Mesh[] = [];
    private view: GraphView = { focus: null, lit: null, edges: null, refs: [] };
    private fresh = new Set<string>();
    private hover: string | null = null;
    private hoverEvent: MouseEvent | null = null;
    private orbit: Orbit = { theta: 0.62, phi: 1.22, r: 1500, target: new Vector3() };
    private framing: Framing | null = null;
    private anim: Anim | null = null;
    private drag: Drag | null = null;
    private frame = 0;
    private fitted = false;
    private disposed = false;
    private edgesDirty = false;
    private physicsTime: number | null = null;
    private w = 1;
    private h = 1;
    private themeSeq = 0;
    private C!: Record<"bg" | "fg" | "muted" | "edge" | "arrow" | "paper", Color> & { tones: Map<string, Color> };
    private labelTheme!: LabelTheme;
    private readonly resizeObserver: ResizeObserver;
    private readonly themeObserver: MutationObserver;
    private readonly handlers: Record<string, EventListener>;
    private readonly onVisibility: () => void;

    constructor(host: HTMLElement, config: GraphConfig, callbacks: GraphCallbacks) {
        this.host = host;
        this.config = config;
        this.callbacks = callbacks;
        if (config.planar)
            this.orbit = { ...(config.headOn ? HEAD_ON_VIEW : PLANAR_VIEW), r: 1500, target: new Vector3() };
        const renderer = new WebGLRenderer({ antialias: true });
        renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
        renderer.outputColorSpace = LinearSRGBColorSpace;
        const canvas = renderer.domElement;
        canvas.tabIndex = 0;
        canvas.setAttribute("role", "img");
        canvas.setAttribute("aria-label", config.text.aria);
        canvas.className = "block size-full touch-none cursor-grab outline-none data-[drag]:cursor-grabbing";
        host.appendChild(canvas);
        this.renderer = renderer;
        this.canvas = canvas;

        this.scene.add(this.camera);
        this.scene.add(new AmbientLight(0xffffff, 0.82 * Math.PI));
        const key = new DirectionalLight(0xffffff, 0.36 * Math.PI);
        key.position.set(0.5, 1, 0.8);
        this.camera.add(key);
        this.scene.add(this.root);
        this.geo = new Map(Object.entries(config.shapes).map(([kind, shape]) => [kind, geometryOf(shape)]));
        const outlines = new Map<BufferGeometry, BufferAttribute>();
        for (const geometry of this.geo.values()) {
            outlines.set(geometry, new EdgesGeometry(geometry).getAttribute("position") as BufferAttribute);
            // 预计算包围球供箭头避让节点表面
            geometry.computeBoundingSphere();
        }
        this.nodeBatches = new NodeBatches(this.root, outlines);
        this.physics = new PhysicsClient(config, () => this.invalidate());
        this.colors();
        this.handlers = this.bind();
        this.onVisibility = () => {
            this.physics.pause(document.hidden);
            if (!document.hidden) this.invalidate();
        };
        this.physics.pause(document.hidden);
        document.addEventListener("visibilitychange", this.onVisibility);
        this.resizeObserver = new ResizeObserver(() => this.resize());
        this.resizeObserver.observe(host);
        this.resize();
        this.themeObserver = new MutationObserver(() => this.colors());
        this.themeObserver.observe(document.documentElement, {
            attributes: true,
            attributeFilter: ["data-theme", "data-theme-kind", "class", "style"],
        });
    }

    private colors() {
        const css = getComputedStyle(document.documentElement);
        const read = (name: string, fallback: string) => new Color((css.getPropertyValue(name) || fallback).trim());
        const fg = read("--fg", "#0b0b0c");
        const muted = read("--fg-muted", "#55555a");
        const edge = read("--border-strong", "#d1d1d3");
        this.C = {
            bg: read("--bg", "#ffffff"),
            fg,
            muted,
            edge,
            // 箭头较边线更深以在明暗主题下清晰辨向
            arrow: edge.clone().lerp(muted, 0.35),
            paper: read("--bg-muted", "#f0f0f1"),
            tones: new Map(
                Object.entries(this.config.tones).map(([tone, name]) => [tone, read(name, `#${fg.getHexString()}`)]),
            ),
        };
        const hex = (c: Color) => `#${c.getHexString()}`;
        this.labelTheme = {
            seq: ++this.themeSeq,
            font: getComputedStyle(this.host).fontFamily || "ui-sans-serif, system-ui, -apple-system, sans-serif",
            fg: hex(fg),
            muted: hex(muted),
            fill: hex(this.C.bg.clone().lerp(fg, 0.05)),
            fillStrong: hex(this.C.bg.clone().lerp(fg, 0.09)),
            live: hex(read("--live", "#a8502f")),
        };
        this.renderer.setClearColor(this.C.bg, 1);
        for (const stub of this.stubs) (stub.mesh.material as MeshBasicMaterial).color.copy(muted);
        this.setFocus(this.view);
    }

    private toneColor(tone: string) {
        return this.C.tones.get(tone) ?? this.C.fg;
    }

    private geometry(kind: string) {
        return this.geo.get(kind) ?? (this.geo.get(this.config.fallbackShape) as BufferGeometry);
    }

    setGraph({
        nodes,
        links,
        physicsLinks,
        stubs = [],
    }: {
        nodes: GraphNode[];
        links: GraphLink[];
        physicsLinks?: GraphPhysicsLink[];
        stubs?: GraphStub[];
    }) {
        this.physics.update(
            nodes.map(({ key, kind, id, lane, x, y, z }) => ({ key, kind, id, lane, x, y, z })),
            physicsLinks ?? links.map(({ source, target }) => ({ source, target, rel: "" })),
        );
        const keep = new Set(nodes.map((node) => node.key));
        for (const [key, item] of this.items) {
            if (keep.has(key)) continue;
            disposeLabel(this.root, item.label);
            this.items.delete(key);
        }
        for (const node of nodes) {
            let item = this.items.get(node.key);
            if (!item || item.data.kind !== node.kind) {
                disposeLabel(this.root, item?.label);
                const mesh = new Mesh(this.geometry(node.kind), this.pickMaterial);
                mesh.userData = { key: node.key };
                const label = createLabel(this.labelGeo, { key: node.key });
                this.root.add(label.mesh);
                item = { mesh, label, data: node, lit: true, fill: this.C.fg, stroke: this.C.fg };
                this.items.set(node.key, item);
            }
            item.data = node;
            const at = this.physics.nodes.get(node.key) ?? node;
            item.mesh.position.set(at.x, at.y, at.z);
        }
        for (const stub of this.stubs) {
            this.root.remove(stub.mesh);
            (stub.mesh.material as MeshBasicMaterial).dispose();
            disposeLabel(this.root, stub.label);
        }
        this.stubs = stubs.map((data) => {
            const mesh = new Mesh(
                this.stubGeo,
                new MeshBasicMaterial({ color: this.C.muted, transparent: true, opacity: 0.8 }),
            );
            mesh.position.set(data.x, data.y, data.z);
            this.root.add(mesh);
            // 环标签置于左侧以避开右侧节点标签
            const label = createLabel(this.labelGeo, { stub: data.lane, anchor: data.anchor });
            this.root.add(label.mesh);
            return { mesh, label, data };
        });
        this.links = links;
        const labelled = new Set(links.flatMap((link) => (link.label ? [link.id] : [])));
        for (const [id, label] of this.linkLabels) {
            if (labelled.has(id)) continue;
            disposeLabel(this.root, label);
            this.linkLabels.delete(id);
        }
        for (const id of labelled) {
            if (this.linkLabels.has(id)) continue;
            const label = createLabel(this.labelGeo, {});
            this.root.add(label.mesh);
            this.linkLabels.set(id, label);
        }
        this.pickMeshes = Array.from(this.items.values(), (item) => item.mesh);
        this.setFocus(this.view);
        if (!this.fitted && nodes.length) {
            this.fitted = true;
            this.fit(true);
        }
    }

    setFocus(view: GraphView) {
        this.view = view;
        const C = this.C;
        const dim = view.lit != null;
        for (const [key, item] of this.items) {
            item.lit = !dim || Boolean(view.lit?.has(key));
            const focused = view.focus === key;
            const status = this.toneColor(item.data.tone);
            item.fill = item.data.solid ? status : C.paper;
            item.stroke = focused ? C.fg : status;
            item.mesh.scale.setScalar((this.config.scale?.[item.data.kind] ?? 1) * (focused ? 1.18 : 1));
        }
        this.nodeBatches.setItems(this.items.values());
        for (const stub of this.stubs)
            (stub.mesh.material as MeshBasicMaterial).opacity = !dim || view.lit?.has(stub.data.anchor) ? 0.8 : 0.1;
        const basePairs: [End, End][] = [];
        const baseArrows: [End, End][] = [];
        const litPairs: [End, End][] = [];
        const litArrows: [End, End][] = [];
        for (const link of this.links) {
            const a = this.items.get(link.source)?.mesh;
            const b = this.items.get(link.target)?.mesh;
            if (!a || !b) continue;
            const [segments, last] = this.segmentsOf(link, a, b);
            basePairs.push(...segments);
            const on =
                dim &&
                (!view.edges || view.edges.has(link.id)) &&
                Boolean(view.lit?.has(link.source)) &&
                Boolean(view.lit?.has(link.target));
            if (on) litPairs.push(...segments);
            (on ? litArrows : baseArrows).push(last);
        }
        const refs: [End, End][] = [];
        for (const [source, target] of view.refs) {
            const a = this.items.get(source)?.mesh;
            const b = this.items.get(target)?.mesh;
            if (a && b) refs.push([a, b]);
        }
        this.setEdgeBatch("base", basePairs, baseArrows, C.edge, C.arrow, dim ? 0.12 : 0.9);
        this.setEdgeBatch("lit", litPairs, litArrows, C.fg, C.fg, 1);
        this.setEdgeBatch("ref", refs, refs, dim ? C.muted : C.edge, dim ? C.muted : C.arrow, 1, true);
        this.edgesDirty = true;
        this.invalidate();
    }

    private segmentsOf(link: GraphLink, a: Mesh, b: Mesh): [[End, End][], [End, End]] {
        if (link.elbow == null || !this.config.planar) return [[[a, b]], [a, b]];
        const x = link.elbow;
        const corner = (end: Mesh): End => ({
            get position() {
                return new Vector3(x, end.position.y, end.position.z);
            },
            geometry: this.arrowGeo,
            scale: CORNER,
        });
        const [p, q] = [corner(a), corner(b)];
        return [
            [
                [a, p],
                [p, q],
                [q, b],
            ],
            [q, b],
        ];
    }

    private setEdgeBatch(
        name: string,
        pairsIn: [End, End][],
        arrowsIn: [End, End][],
        color: Color,
        arrowColor: Color,
        opacity: number,
        dashed = false,
    ) {
        // 自环绘制在节点右侧（24 段圆环）
        const loopPoint = (mesh: Mesh, step: number): End => ({
            get position() {
                const angle = (step * Math.PI * 2) / 24;
                return mesh.position.clone().add(new Vector3(36 + 32 * Math.cos(angle), 32 * Math.sin(angle), 0));
            },
            geometry: mesh.geometry,
            scale: mesh.scale,
        });
        const loops = new Map<End, End[]>();
        for (const [a, b] of pairsIn)
            if (a === b && !loops.has(a))
                loops.set(
                    a,
                    Array.from({ length: 25 }, (_, i) => loopPoint(a as Mesh, i)),
                );
        const loopOf = (end: End) => loops.get(end) as End[];
        const pairs = pairsIn.flatMap(([a, b]): [End, End][] =>
            a === b
                ? loopOf(a)
                      .slice(0, -1)
                      .map((p, i): [End, End] => [p, loopOf(a)[i + 1]])
                : [[a, b]],
        );
        const arrowPairs = arrowsIn.map(([a, b]): [End, End] => (a === b ? [loopOf(a)[16], loopOf(a)[18]] : [a, b]));
        let batch = this.edgeBatches.get(name);
        if (!batch || batch.capacity < pairs.length) {
            if (batch) this.disposeEdgeBatch(batch);
            const capacity = Math.max(1, pairs.length, (batch?.capacity ?? 0) * 2);
            const geometry = new BufferGeometry();
            const positions = new BufferAttribute(new Float32Array(capacity * 6), 3).setUsage(DynamicDrawUsage);
            geometry.setAttribute("position", positions);
            const distances = dashed
                ? new BufferAttribute(new Float32Array(capacity * 2), 1).setUsage(DynamicDrawUsage)
                : null;
            if (distances) geometry.setAttribute("lineDistance", distances);
            const material = dashed ? new LineDashedMaterial({ dashSize: 7, gapSize: 6 }) : new LineBasicMaterial();
            const line = new LineSegments(geometry, material);
            const arrows = new InstancedMesh(this.arrowGeo, new MeshBasicMaterial(), capacity);
            arrows.instanceMatrix.setUsage(DynamicDrawUsage);
            line.frustumCulled = arrows.frustumCulled = false;
            this.root.add(line, arrows);
            batch = { capacity, line, positions, distances, arrows, pairs, arrowPairs };
            this.edgeBatches.set(name, batch);
        }
        const lineMaterial = batch.line.material as LineBasicMaterial;
        const arrowMaterial = batch.arrows.material as MeshBasicMaterial;
        batch.line.geometry.setDrawRange(0, pairs.length * 2);
        lineMaterial.color.copy(color);
        lineMaterial.opacity = opacity;
        lineMaterial.transparent = !dashed && name === "base";
        arrowMaterial.color.copy(arrowColor);
        arrowMaterial.opacity = opacity;
        arrowMaterial.transparent = opacity < 1;
        arrowMaterial.depthWrite = opacity >= 1;
        batch.pairs = pairs;
        batch.arrowPairs = arrowPairs;
    }

    private disposeEdgeBatch({ line, arrows }: EdgeBatch) {
        this.root.remove(line, arrows);
        line.geometry.dispose();
        (line.material as LineBasicMaterial).dispose();
        (arrows.material as MeshBasicMaterial).dispose();
        arrows.dispose();
    }

    private updateEdges() {
        const dir = new Vector3();
        const tip = new Vector3();
        const from = new Vector3();
        const to = new Vector3();
        const rotation = new Quaternion();
        const matrix = new Matrix4();
        const radius = (end: End) => (end.geometry.boundingSphere?.radius ?? 20) * end.scale.x;
        // 圆环中空，连线截断在环外缘
        const hollow = (end: End) => end.geometry.type === "TorusGeometry";
        for (const { pairs, arrowPairs, positions, distances, arrows } of this.edgeBatches.values()) {
            let distance = 0;
            pairs.forEach(([a, b], i) => {
                from.copy(a.position);
                to.copy(b.position);
                if (hollow(a) || hollow(b)) {
                    dir.subVectors(to, from);
                    const length = dir.length();
                    if (length > 1) {
                        dir.divideScalar(length);
                        if (hollow(a)) from.addScaledVector(dir, Math.min(radius(a), length / 2));
                        if (hollow(b)) to.addScaledVector(dir, -Math.min(radius(b), length / 2));
                    }
                }
                positions.setXYZ(i * 2, from.x, from.y, from.z);
                positions.setXYZ(i * 2 + 1, to.x, to.y, to.z);
                if (distances) {
                    distances.setX(i * 2, distance);
                    distance += from.distanceTo(to);
                    distances.setX(i * 2 + 1, distance);
                }
            });
            positions.needsUpdate = true;
            if (distances) distances.needsUpdate = true;
            let count = 0;
            for (const [a, b] of arrowPairs) {
                dir.subVectors(b.position, a.position);
                const length = dir.length();
                if (length < 1) continue;
                dir.divideScalar(length);
                this.arrowRay.set(a.position, dir);
                this.arrowRay.far = length;
                this.arrowHits.length = 0;
                if (b.isObject3D) this.arrowRay.intersectObject(b, false, this.arrowHits);
                const end = b.isObject3D ? (this.arrowHits[0]?.distance ?? length - radius(b)) - ARROW.gap : length;
                if (b.isObject3D && end - radius(a) < ARROW.length * 1.5) continue;
                tip.copy(a.position).addScaledVector(dir, end);
                rotation.setFromUnitVectors(UP, dir);
                arrows.setMatrixAt(count++, matrix.compose(tip, rotation, ONE));
            }
            arrows.count = count;
            arrows.instanceMatrix.needsUpdate = true;
        }
    }

    setFresh(keys: Set<string> | null | undefined) {
        this.fresh = keys ?? new Set();
        this.invalidate();
    }

    private bind() {
        const canvas = this.canvas;
        const release = () => {
            this.physics.release(this.drag?.node);
            this.drag = null;
            delete canvas.dataset.drag;
        };
        const handlers = {
            pointerdown: (event: PointerEvent) => {
                if (this.drag || !event.isPrimary || ![0, 2].includes(event.button)) return;
                this.hoverEvent = null;
                canvas.focus({ preventScroll: true });
                canvas.setPointerCapture(event.pointerId);
                const downHit = event.button === 0 && !event.shiftKey ? this.pick(event) : null;
                this.drag = {
                    x: event.clientX,
                    y: event.clientY,
                    pan: event.button === 2 || event.shiftKey || !this.rotateDrag || Boolean(this.config.planar),
                    button: event.button,
                    pointerId: event.pointerId,
                    moved: 0,
                    node: downHit && "key" in downHit ? downHit.key : null,
                };
                canvas.dataset.drag = "";
            },
            pointermove: (event: PointerEvent) => {
                const drag = this.drag;
                if (!drag) {
                    this.hoverEvent = event;
                    this.invalidate();
                    return;
                }
                if (event.pointerId !== drag.pointerId) return;
                const dx = event.clientX - drag.x;
                const dy = event.clientY - drag.y;
                drag.x = event.clientX;
                drag.y = event.clientY;
                drag.moved += Math.abs(dx) + Math.abs(dy);
                if (drag.moved >= 5) {
                    if (drag.node || drag.pan) this.framing = null;
                    else if (this.framing?.key) this.framing.distance = this.orbit.r;
                }
                if (drag.node) {
                    if (drag.moved < 5) return;
                    this.moveNode(drag.node, dx, dy);
                } else if (drag.pan) this.pan(dx, dy);
                else {
                    this.orbit.theta -= dx * 0.005;
                    this.orbit.phi = clamp(this.orbit.phi - dy * 0.005, 0.15, Math.PI - 0.15);
                }
                this.anim = null;
                this.invalidate();
            },
            pointerup: (event: PointerEvent) => {
                const drag = this.drag;
                if (drag && event.pointerId !== drag.pointerId) return;
                release();
                if (canvas.hasPointerCapture(event.pointerId)) canvas.releasePointerCapture(event.pointerId);
                if (drag?.button !== 0 || drag.moved >= 5) return;
                const hit = this.pick(event);
                if (hit && "stub" in hit) this.callbacks.onStub?.(hit.stub);
                else this.callbacks.onSelect(hit && "key" in hit ? hit.key : null);
            },
            pointercancel: () => {
                release();
                canvas.style.cursor = "";
            },
            lostpointercapture: release,
            pointerleave: () => {
                this.hoverEvent = null;
                if (!this.hover) return;
                this.hover = null;
                canvas.style.cursor = "";
                this.invalidate();
            },
            wheel: (event: WheelEvent) => {
                event.preventDefault();
                const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? canvas.clientHeight : 1;
                this.orbit.r = clamp(
                    this.orbit.r * Math.exp(clamp(event.deltaY * unit, -240, 240) * 0.0012),
                    160,
                    this.farthest(),
                );
                if (this.framing?.key) this.framing.distance = this.orbit.r;
                else this.framing = null;
                this.anim = null;
                this.invalidate();
            },
            dblclick: (event: MouseEvent) => {
                const hit = this.pick(event);
                if (!hit || !("key" in hit)) return;
                this.focusNode(hit.key);
                this.callbacks.onOpen(hit.key);
            },
            keydown: (event: KeyboardEvent) => {
                const o = this.orbit;
                if (event.key.startsWith("Arrow") && (!event.shiftKey || this.config.planar)) {
                    const dx = event.key === "ArrowLeft" ? 30 : event.key === "ArrowRight" ? -30 : 0;
                    const dy = event.key === "ArrowUp" ? 30 : event.key === "ArrowDown" ? -30 : 0;
                    this.pan(dx, dy);
                } else if (event.key === "ArrowLeft") o.theta += 0.08;
                else if (event.key === "ArrowRight") o.theta -= 0.08;
                else if (event.key === "ArrowUp") o.phi = clamp(o.phi - 0.08, 0.15, Math.PI - 0.15);
                else if (event.key === "ArrowDown") o.phi = clamp(o.phi + 0.08, 0.15, Math.PI - 0.15);
                else if (event.key === "+" || event.key === "=") this.zoomBy(1.25);
                else if (event.key === "-") this.zoomBy(1 / 1.25);
                else if (event.key === "0") this.fit();
                else return;
                event.preventDefault();
                if (event.key.startsWith("Arrow")) {
                    this.anim = null;
                    this.framing = null;
                }
                this.invalidate();
            },
            contextmenu: (event: MouseEvent) => event.preventDefault(),
            webglcontextlost: (event: Event) => {
                event.preventDefault();
                cancelAnimationFrame(this.frame);
                this.callbacks.onError?.();
            },
        };
        for (const [name, handler] of Object.entries(handlers))
            canvas.addEventListener(name, handler as EventListener, name === "wheel" ? { passive: false } : undefined);
        return handlers as unknown as Record<string, EventListener>;
    }

    /** 沿屏幕平面按节点当前深度拖动；planar 模式锁定 z = 0。 */
    private moveNode(key: string, dx: number, dy: number) {
        const item = this.items.get(key);
        if (!item) return;
        const depth = -item.mesh.position.clone().applyMatrix4(this.camera.matrixWorldInverse).z;
        const scale =
            (2 * Math.max(depth, this.camera.near) * Math.tan((this.camera.fov * Math.PI) / 360)) /
            Math.max(1, this.canvas.getBoundingClientRect().height);
        item.mesh.position
            .addScaledVector(new Vector3().setFromMatrixColumn(this.camera.matrix, 0), dx * scale)
            .addScaledVector(new Vector3().setFromMatrixColumn(this.camera.matrix, 1), -dy * scale);
        if (this.config.planar) item.mesh.position.z = 0;
        this.physics.drag(key, item.mesh.position);
        this.edgesDirty = true;
    }

    private pan(dx: number, dy: number) {
        this.framing = null;
        const right = new Vector3().setFromMatrixColumn(this.camera.matrix, 0);
        const up = new Vector3().setFromMatrixColumn(this.camera.matrix, 1);
        const s = this.orbit.r * 0.0011;
        this.orbit.target.addScaledVector(right, -dx * s).addScaledVector(up, dy * s);
    }

    /** 拾取光标下节点，标签或展开环；重叠时优先取点亮目标。 */
    private pick(event: MouseEvent): Hit | null {
        const rect = this.canvas.getBoundingClientRect();
        this.pointer.set(
            ((event.clientX - rect.left) / rect.width) * 2 - 1,
            -((event.clientY - rect.top) / rect.height) * 2 + 1,
        );
        const targets: Mesh[] = [...this.pickMeshes];
        for (const item of this.items.values()) if (item.label.mesh.visible) targets.push(item.label.mesh);
        for (const stub of this.stubs) if (stub.label.mesh.visible) targets.push(stub.label.mesh);
        this.ray.setFromCamera(this.pointer, this.camera);
        const hits = this.ray.intersectObjects(targets, false);
        const isLit = (u: Record<string, unknown>) =>
            typeof u.key === "string"
                ? Boolean(this.items.get(u.key)?.lit)
                : !this.view.lit || this.view.lit.has(u.anchor as string);
        const nearestLit = hits.find((h) => isLit(h.object.userData))?.distance ?? Infinity;
        // 细圆环难以精确命中网格，屏幕 16px 内且无更近点亮目标遮挡即判定命中
        for (const [key, item] of this.items) {
            if (item.mesh.geometry.type !== "TorusGeometry") continue;
            this.tmp.copy(item.mesh.position).project(this.camera);
            const x = ((this.tmp.x + 1) / 2) * rect.width;
            const y = ((1 - this.tmp.y) / 2) * rect.height;
            if (
                this.tmp.z >= -1 &&
                this.tmp.z <= 1 &&
                this.camera.position.distanceTo(item.mesh.position) <= nearestLit + 22 &&
                Math.hypot(event.clientX - rect.left - x, event.clientY - rect.top - y) < 16
            )
                return { key };
        }
        for (const stub of this.stubs) {
            this.tmp.copy(stub.mesh.position).project(this.camera);
            const x = ((this.tmp.x + 1) / 2) * rect.width;
            const y = ((1 - this.tmp.y) / 2) * rect.height;
            const dist = this.camera.position.distanceTo(stub.mesh.position);
            if (
                this.tmp.z >= -1 &&
                this.tmp.z <= 1 &&
                dist <= nearestLit + 22 &&
                Math.hypot(event.clientX - rect.left - x, event.clientY - rect.top - y) < 16
            )
                return { stub: stub.data.lane };
        }
        const chosen = hits.find((h) => isLit(h.object.userData)) ?? hits[0];
        return chosen ? (chosen.object.userData as Hit) : null;
    }

    zoomBy(factor: number) {
        this.orbit.r = clamp(this.orbit.r / factor, 160, this.farthest());
        if (this.framing?.key) this.framing.distance = this.orbit.r;
        else this.framing = null;
        this.anim = null;
        this.invalidate();
    }

    /** 镜头最远距离：平面图退到标签仍能逐行放下为止，再远只剩认不出的色块。 */
    private farthest() {
        const row = this.config.planar && this.config.labelRow;
        return row ? this.distanceAt(LABEL_ROW_MIN / row) : 12000;
    }

    /** 平面图达到给定缩放（屏幕像素/世界单位）的镜头距离。 */
    private distanceAt(scale: number) {
        return this.h / (2 * scale * Math.tan((this.camera.fov * Math.PI) / 360));
    }

    /** 平面全图取景：右边界按标签末端算（标签宽度是屏幕像素）；到最远仍放不下时从左上对齐。 */
    private wholePlane(items: Item[], row: number) {
        const inset = this.callbacks.insets?.() ?? { top: 0, right: 0, bottom: 0, left: 0 };
        const width = Math.max(this.w * 0.3, this.w - inset.left - inset.right);
        const height = Math.max(this.h * 0.3, this.h - inset.top - inset.bottom);
        const [min, max] = [new Vector3(Infinity, Infinity), new Vector3(-Infinity, -Infinity)];
        for (const item of items) {
            const pad = nodeRadius(this.config, item.data) * 1.3;
            min.min(this.tmp.copy(item.mesh.position).addScalar(-pad));
            max.max(this.tmp.copy(item.mesh.position).addScalar(pad));
        }
        const tail = (item: Item) => Math.min(width / 2, item.label.w * 1.1);
        const fits = Math.min(
            height / Math.max(120, max.y - min.y),
            ...items.map((item) => (width - tail(item)) / Math.max(120, item.mesh.position.x - min.x)),
        );
        const scale = Math.max(fits / 1.04, LABEL_ROW_MIN / row);
        const right = Math.max(max.x, ...items.map((item) => item.mesh.position.x + tail(item) / scale));
        const [w, h] = [width / scale, height / scale];
        const center = new Vector3(
            (right - min.x <= w ? (min.x + right) / 2 : min.x + w / 2) + (inset.right - inset.left) / 2 / scale,
            (max.y - min.y <= h ? (min.y + max.y) / 2 : max.y - h / 2) + (inset.top - inset.bottom) / 2 / scale,
            0,
        );
        return { center, r: Math.max(240, this.distanceAt(scale)) };
    }

    private framingTarget(key: string | null) {
        const focus = key ? this.items.get(key) : undefined;
        const reach = this.config.focusReach;
        const chain = focus && reach && this.view.focus === key ? this.view.lit : null;
        const items = focus
            ? [focus, ...[...(chain ?? [])].flatMap((k) => this.items.get(k) ?? [])]
            : [...this.items.values()];
        if (!items.length) return null;
        if (!focus && this.config.planar && this.config.labelRow) return this.wholePlane(items, this.config.labelRow);
        const center = focus ? focus.mesh.position.clone() : new Vector3();
        if (!focus) {
            const box = new Box3();
            for (const item of items) box.expandByPoint(item.mesh.position);
            box.getCenter(center);
        }
        const radiusOf = (item: Item) => nodeRadius(this.config, item.data);
        const vertical = (this.camera.fov * Math.PI) / 360;
        const horizontal = Math.atan(Math.tan(vertical) * this.camera.aspect);
        // 平面图按宽高独立适配，立体图按包围球适配
        if (this.config.planar) {
            let [halfX, halfY] = [60, 60];
            for (const item of items) {
                const pad = radiusOf(item) * 1.3;
                halfX = Math.max(halfX, Math.abs(item.mesh.position.x - center.x) + pad);
                halfY = Math.max(halfY, Math.abs(item.mesh.position.y - center.y) + pad);
            }
            if (focus && reach) [halfX, halfY] = [Math.min(halfX, reach), Math.min(halfY, reach)];
            // 避开浮层遮挡区并反向偏移中心使图居中于可见区
            const inset = this.callbacks.insets?.() ?? { top: 0, right: 0, bottom: 0, left: 0 };
            const free = (size: number, a: number, b: number) => Math.max(0.3, (size - a - b) / size);
            const fx = free(this.w, inset.left, inset.right);
            const fy = free(this.h, inset.top, inset.bottom);
            const r = clamp(
                Math.max(halfX / (Math.tan(horizontal) * fx), halfY / (Math.tan(vertical) * fy)) * 1.08,
                240,
                this.farthest(),
            );
            const perPixel = (2 * r * Math.tan(vertical)) / Math.max(1, this.h);
            center.x += ((inset.right - inset.left) / 2) * perPixel;
            center.y += ((inset.top - inset.bottom) / 2) * perPixel;
            return { center, r };
        }
        let radius = focus ? radiusOf(focus) * 4 : 60;
        for (const item of items)
            radius = Math.max(radius, center.distanceTo(item.mesh.position) + radiusOf(item) * 1.3);
        if (focus && reach) radius = Math.min(radius, reach);
        return { center, r: Math.max(240, (radius / Math.sin(Math.min(vertical, horizontal))) * 1.18) };
    }

    fit(instant = false) {
        this.framing = { key: null };
        const target = this.framingTarget(null);
        if (target) this.animateTo(target.center, target.r, instant);
    }

    /** 平面图取景到指定世界矩形并避让浮层。 */
    frameBox(box: { minX: number; minY: number; maxX: number; maxY: number }, instant = false) {
        this.framing = null;
        const vertical = (this.camera.fov * Math.PI) / 360;
        const horizontal = Math.atan(Math.tan(vertical) * this.camera.aspect);
        const inset = this.callbacks.insets?.() ?? { top: 0, right: 0, bottom: 0, left: 0 };
        const free = (size: number, a: number, b: number) => Math.max(0.3, (size - a - b) / size);
        const halfX = Math.max(60, (box.maxX - box.minX) / 2);
        const halfY = Math.max(60, (box.maxY - box.minY) / 2);
        const r = Math.max(
            240,
            Math.max(
                halfX / (Math.tan(horizontal) * free(this.w, inset.left, inset.right)),
                halfY / (Math.tan(vertical) * free(this.h, inset.top, inset.bottom)),
            ),
        );
        const perPixel = (2 * r * Math.tan(vertical)) / Math.max(1, this.h);
        const center = new Vector3(
            (box.minX + box.maxX) / 2 + ((inset.right - inset.left) / 2) * perPixel,
            (box.minY + box.maxY) / 2 + ((inset.top - inset.bottom) / 2) * perPixel,
            0,
        );
        this.animateTo(center, r, instant);
    }

    /** 聚焦节点；立体图从外侧朝向全图中心，平面图保持朝向平移。 */
    focusNode(key: string) {
        if (!this.items.has(key)) return;
        this.framing = { key };
        const target = this.framingTarget(key);
        if (!target) return;
        if (this.config.planar) {
            this.animateTo(target.center, target.r);
            return;
        }
        const field = new Box3();
        for (const item of this.items.values()) field.expandByPoint(item.mesh.position);
        const outward = target.center.clone().sub(field.getCenter(new Vector3()));
        this.animateTo(target.center, target.r, false, outward);
    }

    snapshot(): GraphSnapshot {
        return {
            orbit: { ...this.orbit, target: this.orbit.target.clone() },
            framing: this.framing ? { ...this.framing } : null,
            positions: new Map([...this.physics.nodes].map(([key, n]) => [key, { x: n.x, y: n.y, z: n.z }])),
            pinned: [...this.physics.nodes.values()].filter((n) => n.pinned).map((n) => n.key),
        };
    }

    /** 恢复视角与钉住状态；调用方需先 setGraph 再 restore。 */
    restore(saved: GraphSnapshot) {
        for (const key of saved.pinned) if (this.physics.nodes.has(key)) this.physics.togglePin(key);
        this.orbit = { ...saved.orbit, target: saved.orbit.target.clone() };
        this.framing = saved.framing;
        this.anim = null;
        this.invalidate();
    }

    private animateTo(target: Vector3, r: number, instant = false, outward: Vector3 | null = null) {
        const distance = outward?.length() ?? 0;
        const turn = outward && distance > 0.001;
        const theta = turn ? Math.atan2(outward.x, outward.z) : this.orbit.theta;
        const phi = turn ? clamp(Math.acos(clamp(outward.y / distance, -1, 1)), 0.15, Math.PI - 0.15) : this.orbit.phi;
        const angle = Math.atan2(Math.sin(theta - this.orbit.theta), Math.cos(theta - this.orbit.theta));
        if (instant || reduceMotion() || this.config.still) {
            this.orbit.target.copy(target);
            this.orbit.r = r;
            this.orbit.theta += angle;
            this.orbit.phi = phi;
            this.anim = null;
        } else
            this.anim = {
                t0: performance.now(),
                duration: clamp(
                    650 + this.orbit.target.distanceTo(target) * 0.25 + Math.abs(Math.log(r / this.orbit.r)) * 220,
                    650,
                    1600,
                ),
                from: this.orbit.target.clone(),
                to: target.clone(),
                r0: this.orbit.r,
                r1: r,
                theta0: this.orbit.theta,
                theta1: this.orbit.theta + angle,
                phi0: this.orbit.phi,
                phi1: phi,
            };
        this.invalidate();
    }

    private resize() {
        // 收起的图（display: none）没有尺寸：保留镜头，等重新显示时再量
        if (!this.host.clientWidth || !this.host.clientHeight) return;
        this.w = this.host.clientWidth;
        this.h = this.host.clientHeight;
        this.renderer.setSize(this.w, this.h, false);
        this.camera.aspect = this.w / this.h;
        this.camera.updateProjectionMatrix();
        this.orbit.r = Math.min(this.orbit.r, this.farthest());
        if (this.framing) {
            const target = this.framingTarget(this.framing.key);
            if (target) this.animateTo(target.center, target.r);
        }
        this.invalidate();
    }

    invalidate() {
        if (!this.frame && !this.disposed) this.frame = requestAnimationFrame((now) => this.render(now));
    }

    private render(now: number) {
        this.frame = 0;
        if (document.hidden) return;
        const elapsed = Math.min(50, now - (this.physicsTime ?? now));
        this.physicsTime = now;
        if (this.physics.step(elapsed)) {
            for (const [key, n] of this.physics.nodes) this.items.get(key)?.mesh.position.set(n.x, n.y, n.z);
            for (const stub of this.stubs) {
                const anchor = this.items.get(stub.data.anchor);
                if (anchor) stub.mesh.position.copy(anchor.mesh.position).add(new Vector3(-90, 0, 0));
            }
            this.edgesDirty = true;
        }
        if (this.edgesDirty) {
            this.nodeBatches.updatePositions();
            this.updateEdges();
            this.edgesDirty = false;
        }
        if (this.framing && !this.config.still) {
            const target = this.framingTarget(this.framing.key);
            if (target && this.framing.distance) target.r = this.framing.distance;
            if (target && this.anim) {
                this.anim.to.copy(target.center);
                this.anim.r1 = target.r;
            } else if (target) {
                const blend = reduceMotion() ? 1 : 1 - Math.exp(-elapsed / 100);
                this.orbit.target.lerp(target.center, blend);
                this.orbit.r += (target.r - this.orbit.r) * blend;
                if (this.orbit.target.distanceTo(target.center) > 0.02 || Math.abs(target.r - this.orbit.r) > 0.02)
                    this.invalidate();
            }
        }
        if (this.anim) {
            const a = this.anim;
            const k = clamp((now - a.t0) / a.duration, 0, 1);
            const e = k * k * k * (k * (k * 6 - 15) + 10);
            this.orbit.target.lerpVectors(a.from, a.to, e);
            this.orbit.theta = a.theta0 + (a.theta1 - a.theta0) * e;
            this.orbit.phi = a.phi0 + (a.phi1 - a.phi0) * e;
            this.orbit.r = Math.exp(Math.log(a.r0) + Math.log(a.r1 / a.r0) * e);
            if (k >= 1) this.anim = null;
        }
        const o = this.orbit;
        this.camera.position.set(
            o.target.x + o.r * Math.sin(o.phi) * Math.sin(o.theta),
            o.target.y + o.r * Math.cos(o.phi),
            o.target.z + o.r * Math.sin(o.phi) * Math.cos(o.theta),
        );
        this.camera.lookAt(o.target);
        this.camera.updateMatrixWorld();
        for (const stub of this.stubs) stub.mesh.quaternion.copy(this.camera.quaternion);
        this.placeLabels();
        if (this.hoverEvent) {
            const hit = this.pick(this.hoverEvent);
            this.hoverEvent = null;
            const next = hit ? ("key" in hit ? hit.key : hit.stub) : null;
            if (next !== this.hover) {
                this.hover = next;
                this.placeLabels();
            }
            this.canvas.style.cursor = this.hover ? "pointer" : "";
        }
        this.renderer.render(this.scene, this.camera);
        if (this.anim && !document.hidden) this.invalidate();
    }

    /** 强调标签优先显示，其余受 budget 限制；平面图随行距缩小标签，按输入顺序去重防叠。 */
    private placeLabels() {
        const view = this.view;
        let budget = this.config.labelBudget ?? LABEL_BUDGET;
        const strong = (key: string) => key === view.focus || key === this.hover || this.fresh.has(key);
        const emphasized = (key: string) => strong(key) || Boolean(view.focus && view.lit?.has(key));
        const pxPerUnit = this.h / (2 * this.orbit.r * Math.tan((this.camera.fov * Math.PI) / 360));
        const row = this.config.planar ? this.config.labelRow : undefined;
        const shrink = row ? labelShrink(pxPerUnit * row) : 1;
        // 标签右侧到最近下级图形为止的位置
        const until = new Map<string, number>();
        if (row)
            for (const link of this.links) {
                const kid = this.items.get(link.target);
                if (!kid || link.elbow == null) continue;
                const left = kid.mesh.position.x - (kid.mesh.geometry.boundingSphere?.radius ?? 20);
                until.set(link.source, Math.min(until.get(link.source) ?? Infinity, left));
            }
        const taken: { l: number; r: number; t: number; b: number }[] = [];
        const free = (label: LabelRecord, w = label.w, h = label.h) => {
            this.tmp.copy(label.mesh.position).project(this.camera);
            const x = ((this.tmp.x + 1) / 2) * this.w;
            const y = ((1 - this.tmp.y) / 2) * this.h;
            const box = {
                l: x - w / 2,
                r: x + w / 2,
                t: y - h / 2,
                b: y + h / 2,
            };
            const m = LABEL_MARGIN * shrink - 0.01;
            if (taken.some((o) => box.l < o.r + m && box.r + m > o.l && box.t < o.b + m && box.b + m > o.t))
                return false;
            taken.push(box);
            return true;
        };
        const ordered = [...this.items].sort(([a], [b]) => Number(strong(b)) - Number(strong(a)));
        let named = 0;
        for (const [key, item] of ordered) {
            const priority = emphasized(key);
            if (!priority && budget <= 0) {
                item.label.mesh.visible = false;
                continue;
            }
            const k = strong(key) ? 1 : shrink;
            paintLabel(
                item.label,
                {
                    text: item.data.title,
                    badge: this.fresh.has(key) ? (this.config.text.fresh ?? "") : (item.data.badge ?? ""),
                    quiet: !this.fresh.has(key),
                    focused: key === view.focus,
                    hovered: key === this.hover,
                    lit: item.lit,
                    room:
                        k < 1
                            ? ((until.get(key) ?? Infinity) - item.mesh.position.x) * (pxPerUnit / k) - 16
                            : undefined,
                },
                this.labelTheme,
            );
            const radius = (item.mesh.geometry.boundingSphere?.radius ?? 20) * item.mesh.scale.x;
            const placed = placeLabel(
                item.label.mesh,
                item.mesh.position,
                radius,
                { w: item.label.w * k, h: item.label.h * k },
                this.camera,
                this.w,
                this.h,
            );
            // 选中与悬停的标签保持原大小并浮在上层，占位仍按一行算，不挤掉上下行
            if (placed && k > shrink) {
                item.label.mesh.translateZ(1);
                item.label.mesh.updateMatrixWorld();
            }
            if (
                placed &&
                this.config.planar &&
                !free(item.label, item.label.w * k, item.label.h * shrink) &&
                !strong(key)
            ) {
                item.label.mesh.visible = false;
                continue;
            }
            if (placed) named++;
            if (placed && !priority) budget--;
        }
        const labels = `${named}/${this.items.size}`;
        if (this.canvas.dataset.labels !== labels) this.canvas.dataset.labels = labels;
        for (const stub of this.stubs) {
            paintLabel(
                stub.label,
                {
                    text: stub.data.label,
                    hovered: this.hover === stub.data.lane,
                    muted: true,
                    lit: !view.lit || view.lit.has(stub.data.anchor),
                },
                this.labelTheme,
            );
            placeLabel(stub.label.mesh, stub.mesh.position, 21, stub.label, this.camera, this.w, this.h, -1);
        }
        // 边标签贴于线上距终点回退处，与已放标签重叠时隐藏
        const at = new Vector3();
        for (const link of this.links) {
            const label = this.linkLabels.get(link.id);
            if (!label) continue;
            const a = this.items.get(link.source);
            const b = this.items.get(link.target);
            if (!a || !b || !link.label || shrink < 1) {
                label.mesh.visible = false;
                continue;
            }
            const from =
                link.elbow != null && this.config.planar
                    ? new Vector3(link.elbow, b.mesh.position.y, b.mesh.position.z)
                    : a.mesh.position;
            const length = from.distanceTo(b.mesh.position);
            at.lerpVectors(b.mesh.position, from, Math.min(0.5, LINK_LABEL_BACK / Math.max(1, length)));
            paintLabel(label, { text: link.label, muted: true, lit: a.lit && b.lit }, this.labelTheme);
            const placed = placeLabel(label.mesh, at, 0, label, this.camera, this.w, this.h, 0);
            if (placed && !free(label)) label.mesh.visible = false;
        }
    }

    dispose() {
        this.disposed = true;
        cancelAnimationFrame(this.frame);
        this.resizeObserver.disconnect();
        this.themeObserver.disconnect();
        document.removeEventListener("visibilitychange", this.onVisibility);
        for (const [name, handler] of Object.entries(this.handlers)) this.canvas.removeEventListener(name, handler);
        this.physics.dispose();
        for (const item of this.items.values()) disposeLabel(this.root, item.label);
        for (const label of this.linkLabels.values()) disposeLabel(this.root, label);
        for (const stub of this.stubs) {
            (stub.mesh.material as MeshBasicMaterial).dispose();
            disposeLabel(this.root, stub.label);
        }
        this.labelGeo.dispose();
        this.nodeBatches.dispose();
        this.pickMaterial.dispose();
        for (const batch of this.edgeBatches.values()) this.disposeEdgeBatch(batch);
        for (const geometry of this.geo.values()) geometry.dispose();
        this.stubGeo.dispose();
        this.arrowGeo.dispose();
        this.renderer.dispose();
        this.canvas.remove();
    }
}
