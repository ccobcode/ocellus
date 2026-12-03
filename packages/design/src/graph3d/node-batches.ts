import {
    BufferAttribute,
    BufferGeometry,
    type Color,
    DynamicDrawUsage,
    InstancedMesh,
    LineBasicMaterial,
    LineSegments,
    type Mesh,
    MeshLambertMaterial,
    type Object3D,
} from "three";

export interface BatchItem {
    mesh: Mesh;
    lit: boolean;
    fill: Color;
    stroke: Color;
}

interface Batch {
    items: BatchItem[];
    capacity: number;
    faces?: InstancedMesh;
    lines?: LineSegments;
    outline?: BufferAttribute;
}

/** 按几何体与 lit 状态合批绘制节点 (InstancedMesh 面 + LineSegments 描边). */
export class NodeBatches {
    private batches = new Map<string, Batch>();

    constructor(
        private root: Object3D,
        private outlines: Map<BufferGeometry, BufferAttribute>,
    ) {}

    setItems(items: Iterable<BatchItem>) {
        for (const batch of this.batches.values()) batch.items.length = 0;
        for (const item of items) {
            const key = `${item.mesh.geometry.id}:${item.lit}`;
            const batch = this.batches.get(key) ?? { items: [], capacity: 0 };
            this.batches.set(key, batch);
            batch.items.push(item);
        }
        for (const [key, batch] of this.batches) {
            if (!batch.items.length) {
                this.disposeBatch(batch);
                this.batches.delete(key);
                continue;
            }
            const { mesh, lit } = batch.items[0];
            const outline = this.outlines.get(mesh.geometry);
            if (!outline) continue;
            if (!batch.faces || batch.capacity < batch.items.length) {
                const capacity = Math.max(batch.items.length, batch.capacity * 2);
                this.disposeBatch(batch);
                const opacity = lit ? 1 : 0.13;
                const faces = new InstancedMesh(
                    mesh.geometry,
                    new MeshLambertMaterial({ flatShading: true, transparent: !lit, opacity, depthWrite: lit }),
                    capacity,
                );
                faces.instanceMatrix.setUsage(DynamicDrawUsage);
                const lineGeometry = new BufferGeometry();
                for (const name of ["position", "color"]) {
                    const attr = new BufferAttribute(new Float32Array(capacity * outline.count * 3), 3);
                    lineGeometry.setAttribute(name, attr.setUsage(DynamicDrawUsage));
                }
                const lines = new LineSegments(
                    lineGeometry,
                    new LineBasicMaterial({ vertexColors: true, transparent: !lit, opacity }),
                );
                faces.frustumCulled = lines.frustumCulled = false;
                this.root.add(faces, lines);
                Object.assign(batch, { capacity, faces, lines, outline });
            }
            const faces = batch.faces as InstancedMesh;
            const lines = batch.lines as LineSegments;
            faces.count = batch.items.length;
            lines.geometry.setDrawRange(0, batch.items.length * outline.count);
            const colors = lines.geometry.getAttribute("color") as BufferAttribute;
            batch.items.forEach(({ fill, stroke }, i) => {
                faces.setColorAt(i, fill);
                for (let j = 0; j < outline.count; j++)
                    colors.setXYZ(i * outline.count + j, stroke.r, stroke.g, stroke.b);
            });
            if (faces.instanceColor) faces.instanceColor.needsUpdate = true;
            colors.needsUpdate = true;
        }
    }

    updatePositions() {
        for (const { faces, lines, outline, items } of this.batches.values()) {
            if (!faces || !lines || !outline) continue;
            const positions = lines.geometry.getAttribute("position") as BufferAttribute;
            items.forEach(({ mesh }, i) => {
                // 拾取与箭头的射线也读它的 matrixWorld
                mesh.updateMatrixWorld();
                faces.setMatrixAt(i, mesh.matrix);
                const { x, y, z } = mesh.position;
                const scale = mesh.scale.x;
                for (let j = 0; j < outline.count; j++)
                    positions.setXYZ(
                        i * outline.count + j,
                        x + outline.getX(j) * scale,
                        y + outline.getY(j) * scale,
                        z + outline.getZ(j) * scale,
                    );
            });
            faces.instanceMatrix.needsUpdate = positions.needsUpdate = true;
        }
    }

    private disposeBatch(batch: Batch) {
        if (!batch.faces || !batch.lines) return;
        this.root.remove(batch.faces, batch.lines);
        (batch.faces.material as MeshLambertMaterial).dispose();
        batch.faces.dispose();
        (batch.lines.material as LineBasicMaterial).dispose();
        batch.lines.geometry.dispose();
        batch.faces = batch.lines = undefined;
    }

    dispose() {
        for (const batch of this.batches.values()) this.disposeBatch(batch);
        this.batches.clear();
    }
}
