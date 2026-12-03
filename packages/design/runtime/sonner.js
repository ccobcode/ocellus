const m = globalThis.__OCELLUS_SHARED__ && globalThis.__OCELLUS_SHARED__.sonner;
if (!m) throw new Error("[ocellus] sonner shim: __OCELLUS_SHARED__.sonner is not initialized");
export default m.default || m;
export const { toast, Toaster, useSonner } = m;
