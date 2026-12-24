import { LanguageDescription } from "@codemirror/language";
import { languages as known } from "@codemirror/language-data";

// 覆盖 language-data 默认 Markdown 解析器以支持开头 YAML frontmatter。
const markdown = LanguageDescription.of({
    name: "Markdown",
    extensions: ["md", "markdown", "mkd"],
    load: async () => {
        const [{ markdown }, { yamlFrontmatter }] = await Promise.all([
            import("@codemirror/lang-markdown"),
            import("@codemirror/lang-yaml"),
        ]);
        return yamlFrontmatter({ content: markdown() });
    },
});
export const languages = [markdown, ...known];

export function languageOfFile(path: string): LanguageDescription | null {
    const name = path.slice(path.lastIndexOf("/") + 1);
    return (
        LanguageDescription.matchFilename(languages, name) ??
        LanguageDescription.matchFilename(languages, name.toLowerCase())
    );
}

export function languageNamed(name: string): LanguageDescription | null {
    const key = name.trim().toLowerCase();
    return (
        LanguageDescription.matchLanguageName(languages, key, false) ??
        LanguageDescription.matchFilename(languages, `.${key}`)
    );
}
