// agent 领域门面（会话，团队，Automator，引用，见 @docs/architecture.md）：跨领域仅从此处导入。
export { ArticleMarkdown } from "./harness/workspace/chat-markdown";
export {
    pluginPath,
    type PluginState,
    type PluginViewInfo,
    pluginViews,
    usePlugins,
    useWorkspaceTeamOptions,
    useWorkspaceTeams,
} from "./lib/client";
export { SessionName, useWorkspaceName, useWorkspaceNameOf, WorkspaceName } from "./lib/names";
export { type FormSession, useFormSession, useFormSessionByID } from "./lib/forms";
export type { PluginTools } from "./feed/registries/tools";
export type { PluginMentionKindInfo } from "./lib/plugin-mentions";
export {
    type MentionRenderer,
    paneIcon,
    PluginBoundary,
    type PluginPaneRef,
    type PluginTabRef,
    providePluginHost,
} from "./plugin-port";
