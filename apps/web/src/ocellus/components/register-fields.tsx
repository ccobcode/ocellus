import { Field, Input, Textarea } from "@ocellus/design";
import * as React from "react";
import { useT } from "@/i18n";
import type { HostRegisterItem } from "@/ocellus/lib/client";

/** 登记主机与发起测绘两张表单共有的输入。 */

interface RegisterForm {
    origin_of: string;
    remark: string;
}

/** 每行一个目标，去掉首尾空白与重复，最多 500 个。 */
export function parseTargets(raw: string): string[] {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const part of raw.split(/\n+/)) {
        const v = part.trim();
        if (!v || seen.has(v)) continue;
        seen.add(v);
        out.push(v);
        if (out.length >= 500) break;
    }
    return out;
}

/** 各目标的登记条目；来源只对单个目标有意义，多个时不带。 */
export function registerItems(targets: string[], form: RegisterForm): HostRegisterItem[] {
    const remark = form.remark.trim();
    const originOf = targets.length === 1 ? form.origin_of.trim() : "";
    return targets.map((target) => ({
        target,
        ...(originOf ? { origin_of: originOf } : {}),
        ...(remark ? { remark } : {}),
    }));
}

export function TargetsField({ value, onChange }: { value: string; onChange: (value: string) => void }) {
    const t = useT();
    const id = React.useId();
    return (
        <Field label={t("hosts.form.targets")} htmlFor={id} required hint={t("hosts.form.targetsHint")}>
            <Textarea
                id={id}
                rows={4}
                placeholder={"app.example.com\napi.example.com\n203.0.113.10"}
                value={value}
                onChange={(e) => onChange(e.target.value)}
                className="font-mono text-xs"
                autoFocus
            />
        </Field>
    );
}

export function OriginFields({
    form,
    many,
    onChange,
}: {
    form: RegisterForm;
    many: boolean;
    onChange: (patch: Partial<RegisterForm>) => void;
}) {
    const t = useT();
    const originID = React.useId();
    const remarkID = React.useId();
    return (
        <>
            <Field label={t("hosts.form.originOf")} htmlFor={originID} hint={t("hosts.form.originOfHint")}>
                <Input
                    id={originID}
                    placeholder="example.com"
                    value={form.origin_of}
                    disabled={many}
                    onChange={(e) => onChange({ origin_of: e.target.value })}
                    className="font-mono"
                />
            </Field>
            <Field label={t("hosts.form.remark")} htmlFor={remarkID}>
                <Input id={remarkID} value={form.remark} onChange={(e) => onChange({ remark: e.target.value })} />
            </Field>
        </>
    );
}
