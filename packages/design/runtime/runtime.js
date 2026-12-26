const m = globalThis.__OCELLUS_SHARED__ && globalThis.__OCELLUS_SHARED__["@ocellus/runtime"];
if (!m) throw new Error("[ocellus] runtime shim: __OCELLUS_SHARED__ is not initialized");
export const {
    useFetch,
    saveRow,
    useFact,
    touches,
    pluginPath,
    useWorkspaceNav,
    useLocale,
    useT,
    ArticleMarkdown,
    SessionName,
    useWorkspaceTeams,
    useWorkspaceTeamOptions,
    useOptionSearch,
    useOptionLabel,
    pluginHref,
    usePageTitle,
} = m;
