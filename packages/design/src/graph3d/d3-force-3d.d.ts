// d3-force-3d 缺少官方类型声明, 仅声明本图引擎使用的子集.
declare module "d3-force-3d" {
    type Accessor<T, R> = R | ((item: T) => R);

    type Force<_N> = (alpha: number) => void;

    export interface Simulation<N> {
        nodes(): N[];
        nodes(nodes: N[]): this;
        force(name: string): Force<N> | undefined;
        force(name: string, force: Force<N> | null): this;
        alpha(): number;
        alpha(alpha: number): this;
        alphaMin(): number;
        alphaDecay(decay: number): this;
        velocityDecay(decay: number): this;
        tick(iterations?: number): this;
        stop(): this;
    }

    export interface ManyBodyForce<N> extends Force<N> {
        strength(strength: Accessor<N, number>): this;
        distanceMin(distance: number): this;
        distanceMax(distance: number): this;
    }

    export interface CollideForce<N> extends Force<N> {
        iterations(iterations: number): this;
    }

    export interface LinkForce<N, L> extends Force<N> {
        links(): L[];
        id(id: (node: N) => string): this;
        distance(distance: Accessor<L, number>): this;
        strength(strength: Accessor<L, number>): this;
    }

    export interface PositionForce<N> extends Force<N> {
        strength(strength: Accessor<N, number>): this;
    }

    export function forceSimulation<N>(nodes?: N[], numDimensions?: number): Simulation<N>;
    export function forceManyBody<N>(): ManyBodyForce<N>;
    export function forceCollide<N>(radius?: Accessor<N, number>): CollideForce<N>;
    export function forceLink<N, L>(links?: L[]): LinkForce<N, L>;
    export function forceX<N>(x?: Accessor<N, number>): PositionForce<N>;
    export function forceY<N>(y?: Accessor<N, number>): PositionForce<N>;
    export function forceZ<N>(z?: Accessor<N, number>): PositionForce<N>;
}
