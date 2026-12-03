export const DEFAULT_VIEWPORT = { width: 1280, height: 800 };

export function clampInt(val, min, max, fallback) {
    if (val === undefined || val === null || val === "") return fallback;
    const n = Number(val);
    if (!Number.isFinite(n)) return fallback;
    return Math.min(max, Math.max(min, Math.trunc(n)));
}

export function buildContextOptions(raw) {
    const out = {
        ignoreHTTPSErrors: true,
        viewport: { ...DEFAULT_VIEWPORT },
    };
    if (!raw || typeof raw !== "object") {
        return out;
    }
    if (raw.viewport && typeof raw.viewport === "object") {
        out.viewport = {
            width: clampInt(raw.viewport.width, 320, 3840, DEFAULT_VIEWPORT.width),
            height: clampInt(raw.viewport.height, 240, 2160, DEFAULT_VIEWPORT.height),
        };
    }
    for (const [from, to] of [
        ["user_agent", "userAgent"],
        ["locale", "locale"],
        ["timezone_id", "timezoneId"],
    ]) {
        if (typeof raw[from] === "string" && raw[from].trim()) {
            out[to] = raw[from].trim();
        }
    }
    return out;
}

export const CONTEXT_OPTION_KEYS = ["viewport", "user_agent", "locale", "timezone_id"];

export function mergeContextOptions(current, next) {
    if (next === undefined || next === null) return { ...current };
    if (typeof next !== "object" || Array.isArray(next)) {
        throw new Error(`session.recreate takes an object with ${CONTEXT_OPTION_KEYS.join(", ")}`);
    }
    const unknown = Object.keys(next).filter((k) => !CONTEXT_OPTION_KEYS.includes(k));
    if (unknown.length > 0) {
        throw new Error(
            `session.recreate: unknown option ${unknown.join(", ")} (allowed: ${CONTEXT_OPTION_KEYS.join(", ")})`,
        );
    }
    const out = { ...current };
    for (const [k, v] of Object.entries(next)) {
        if (k === "viewport") {
            if (!v || typeof v !== "object" || Object.keys(v).some((vk) => vk !== "width" && vk !== "height")) {
                throw new Error("session.recreate: viewport is {width, height}");
            }
            out.viewport = {
                width: clampInt(v.width, 320, 3840, DEFAULT_VIEWPORT.width),
                height: clampInt(v.height, 240, 2160, DEFAULT_VIEWPORT.height),
            };
        } else if (typeof v === "string" && v.trim()) {
            out[k] = v.trim();
        } else {
            delete out[k];
        }
    }
    return out;
}

// Truncates str to <= maxBytes without splitting multi-byte UTF-8 sequences.
export function truncateUTF8(str, maxBytes) {
    const buf = Buffer.from(str, "utf8");
    if (buf.length <= maxBytes) return { text: str, truncated: false };
    let end = maxBytes;
    while (end > 0 && (buf[end] & 0xc0) === 0x80) end--;
    return { text: buf.subarray(0, end).toString("utf8"), truncated: true };
}
