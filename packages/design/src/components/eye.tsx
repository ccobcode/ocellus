import type * as React from "react";
import { cn, slots } from "../utils.js";

const barbCount = (size: number) => (size >= 64 ? 60 : size >= 32 ? 36 : size >= 20 ? 18 : size > 14 ? 14 : 10);

export function EyeGauge({
    value,
    size = 40,
    live = false,
    spin = false,
    hollow = false,
    label,
    children,
    className,
}: {
    value: number;
    size?: number;
    live?: boolean;
    spin?: boolean;
    hollow?: boolean;
    label?: string;
    children?: React.ReactNode;
    className?: string;
}) {
    const n = barbCount(size);
    const on = spin ? n : Math.round(Math.min(1, Math.max(0, value)) * n);
    const strong = size >= 64 ? 1.5 : 1.25;
    const around = { transformBox: "view-box", transformOrigin: "50px 50px" } as const;
    return (
        <svg
            viewBox="0 0 100 100"
            width={size}
            height={size}
            role={label ? "img" : undefined}
            aria-label={label}
            aria-hidden={label ? undefined : true}
            className={cn("shrink-0 overflow-visible", live ? "text-live" : "text-foreground", className)}
        >
            <g
                strokeLinecap="round"
                className={cn(spin && "animate-eye-scan motion-reduce:animate-none")}
                style={spin ? around : undefined}
            >
                {slots(n).map(({ key, at: i }) => {
                    const a = -Math.PI / 2 + (i * 2 * Math.PI) / n;
                    const active = i < on;
                    const outer = active ? 46 : 36;
                    return (
                        <line
                            key={key}
                            x1={50 + 27 * Math.cos(a)}
                            y1={50 + 27 * Math.sin(a)}
                            x2={50 + outer * Math.cos(a)}
                            y2={50 + outer * Math.sin(a)}
                            vectorEffect="non-scaling-stroke"
                            strokeWidth={active ? strong : 1}
                            opacity={spin ? 0.15 + (0.85 * (i + 1)) / n : undefined}
                            className={
                                active
                                    ? cn(
                                          "stroke-current",
                                          live && !spin && "animate-eye-barbs motion-reduce:animate-none",
                                      )
                                    : "stroke-[color-mix(in_oklab,var(--fg)_30%,transparent)]"
                            }
                        />
                    );
                })}
            </g>
            {hollow ? null : (
                <g className={cn(live && "animate-eye-pupil motion-reduce:animate-none")} style={around}>
                    <ellipse
                        cx="50"
                        cy="50"
                        rx={children ? 21 : 19}
                        ry={children ? 19 : 16}
                        transform="rotate(-35 50 50)"
                        className="fill-current"
                    />
                </g>
            )}
            {children && !hollow ? (
                <text
                    x="50"
                    y="50"
                    dy="0.35em"
                    textAnchor="middle"
                    fontSize="16"
                    className="fill-background font-semibold tabular-nums"
                >
                    {children}
                </text>
            ) : null}
        </svg>
    );
}

export function LiveEye({
    size = 16,
    hollow,
    label,
    className,
}: {
    size?: number;
    hollow?: boolean;
    label?: string;
    className?: string;
}) {
    return <EyeGauge value={1} size={size} live spin hollow={hollow} label={label} className={className} />;
}

export function StillEye({ size = 14, label, className }: { size?: number; label?: string; className?: string }) {
    return <EyeGauge value={1} size={size} label={label} className={className} />;
}

export function ClosedEye({ label, className }: { label?: string; className?: string }) {
    return (
        <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.25"
            strokeLinecap="round"
            role={label ? "img" : undefined}
            aria-label={label}
            aria-hidden={label ? undefined : true}
            className={cn("size-4 shrink-0 text-subtle-foreground", className)}
        >
            <path d="M4 10.5 Q12 16.5 20 10.5" vectorEffect="non-scaling-stroke" />
            <path
                d="M7 13.2 6 15.4M10.3 14.6 9.9 17M13.7 14.6 14.1 17M17 13.2 18 15.4"
                vectorEffect="non-scaling-stroke"
            />
        </svg>
    );
}
