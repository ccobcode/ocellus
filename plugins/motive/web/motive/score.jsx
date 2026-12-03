// 0-10 分重要度量具 (采用 @ocellus/design EyeGauge 与 --sev-* 分档色).
import { EyeGauge } from "@ocellus/design";

export const tierOfScore = (score) => (score >= 9 ? "critical" : score >= 7 ? "high" : score >= 4 ? "medium" : "low");
const TIER_TEXT = {
    critical: "text-sev-critical",
    high: "text-sev-high",
    medium: "text-sev-medium",
    low: "text-sev-low",
};

export const scoreOf = (value) => {
    if (value === null || value === undefined || value === "") return null;
    const score = Number(value);
    return Number.isFinite(score) ? Math.max(0, Math.min(10, score)) : null;
};

export const scoreText = (score) => (Number.isInteger(score) ? String(score) : score.toFixed(1));

export function Severity({ value, label, size = 20, children }) {
    const score = scoreOf(value);
    if (score === null) return null;
    return (
        <span className="inline-flex items-center gap-2">
            <EyeGauge
                value={score / 10}
                size={size}
                className={TIER_TEXT[tierOfScore(score)]}
                label={`${label} ${scoreText(score)} / 10`}
            />
            <span className="text-xs tabular-nums text-foreground">
                {scoreText(score)}
                {children}
            </span>
        </span>
    );
}
