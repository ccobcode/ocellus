import { BookOpen, Replace } from "lucide-react";
import { useWorkspaceSkills } from "@/agent/lib/skills";
import { Band, BandAside, CategoryTag } from "@ocellus/design";
import { ListLine, ListLineRow } from "@ocellus/design";
import { useOpenFile } from "@/editor";
import { useT } from "@/i18n";

/** 展示工作空间项目级 Skill 列表，点击在右侧文件区打开；无项目级 Skill 时隐藏。 */
export function SkillsBand({ workspaceID, className }: { workspaceID: number; className?: string }) {
    const t = useT();
    const skills = useWorkspaceSkills(workspaceID);
    const openFile = useOpenFile();
    const project = (skills.data ?? []).filter((s) => s.scope === "project");
    if (project.length === 0) return null;
    return (
        <Band title={t("settings.skills")} aside={<BandAside>{project.length}</BandAside>} className={className}>
            <ListLine topBorder>
                {project.map((s) => (
                    <ListLineRow
                        key={s.name}
                        chevron={Boolean(s.path && openFile)}
                        lead={<BookOpen aria-hidden className="size-4 shrink-0 text-muted-foreground" />}
                        title={
                            <span className="flex min-w-0 items-center gap-2">
                                <span className="truncate">{s.name}</span>
                                {s.overrides ? (
                                    <CategoryTag icon={Replace}>{t("workspace.skills.overrides")}</CategoryTag>
                                ) : null}
                            </span>
                        }
                        sub={
                            s.description ? (
                                <span className="truncate text-xs text-muted-foreground">{s.description}</span>
                            ) : undefined
                        }
                        hint={s.description}
                        onClick={s.path && openFile ? () => openFile(s.path as string) : undefined}
                    />
                ))}
            </ListLine>
        </Band>
    );
}
