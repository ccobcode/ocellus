const m = globalThis.__OCELLUS_SHARED__ && globalThis.__OCELLUS_SHARED__["react/jsx-runtime"];
if (!m) throw new Error("[ocellus] react/jsx-runtime shim: __OCELLUS_SHARED__ is not initialized");
export default m.default || m;
export const { Fragment, jsx, jsxs } = m;
