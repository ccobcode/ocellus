import { simplePairs } from "../frontmatter.js";
import { cn } from "../utils.js";
import { CodeBlock } from "./code-block.js";

export function Frontmatter({ meta, className }: { meta: string; className?: string }) {
    const pairs = simplePairs(meta);
    if (!pairs) return <CodeBlock value={meta} lang="yaml" />;
    return (
        <div className={cn("not-md overflow-x-auto border-y border-border-strong", className)}>
            <table className="w-full text-sm">
                <tbody>
                    {pairs.map(([k, v], n) => (
                        <tr key={k} className={cn(n > 0 && "border-t border-border-subtle")}>
                            <th className="w-px py-2 pr-4 text-left align-top font-mono text-xs font-medium whitespace-nowrap text-muted-foreground">
                                {k}
                            </th>
                            <td className="py-2 align-top break-words">{v}</td>
                        </tr>
                    ))}
                </tbody>
            </table>
        </div>
    );
}
