// Console checks that unit tests cannot see, against the built console in headless Chrome. Each file under checks/ opens
// with the rules it holds and they run in the order below; one rule is checked across several of them (layout,
// hierarchy, settings, org-overview):
// - a control's shape follows the decision's: one of a few options that mean different things is single-choice cards (a radio
//   group) with every option's meaning in view, as tiles when there are two to four short ones (what an exclusion stops, the workspace's run mode,
//   Appearance's themes), a dialog's pages and a detail's sections are tabs (a tab list and its panel), an on/off value is
//   a switch field;
// Serves the console build (deploy/web) with fixture API data (fixtures/: Ocellus's and the runtime's) and drives Chrome
// over the DevTools pipe.
// Run: pnpm -C apps/web build && node scripts/console-browser/run.mjs. ONLY=<check>[,<check>] runs only those checks; a
// check can lean on what the ones before it left on the page, so the full run is the one that counts.
import { rm } from "node:fs/promises";
import { server } from "./server.mjs";
import { chrome, profile } from "./chrome.mjs";
import { openPage } from "./page.mjs";
import layout from "./checks/layout.mjs";
import overview from "./checks/overview.mjs";
import frames from "./checks/frames.mjs";
import orgFrame from "./checks/org-frame.mjs";
import orgSections from "./checks/org-sections.mjs";
import orgPages from "./checks/org-pages.mjs";
import findingDetail from "./checks/finding-detail.mjs";
import columns from "./checks/columns.mjs";
import rowActions from "./checks/row-actions.mjs";
import recordTabs from "./checks/record-tabs.mjs";
import recordDetails from "./checks/record-details.mjs";
import ledgers from "./checks/ledgers.mjs";
import mobile from "./checks/mobile.mjs";
import pickers from "./checks/pickers.mjs";
import graph from "./checks/graph.mjs";
import derivation from "./checks/derivation.mjs";
import stress from "./checks/stress.mjs";
import timeline from "./checks/timeline.mjs";
import keyboard from "./checks/keyboard.mjs";
import history from "./checks/history.mjs";
import tabs from "./checks/tabs.mjs";
import terminalColors from "./checks/terminal-colors.mjs";
import internalSession from "./checks/internal-session.mjs";
import modelFallback from "./checks/model-fallback.mjs";
import documents from "./checks/documents.mjs";
import sidebar from "./checks/sidebar.mjs";
import settings from "./checks/settings.mjs";
import settingsEdges from "./checks/settings-edges.mjs";
import notifications from "./checks/notifications.mjs";
import settingsPanes from "./checks/settings-panes.mjs";
import teamSessions from "./checks/team-sessions.mjs";
import recon from "./checks/recon.mjs";
import expkit from "./checks/expkit.mjs";
import browserSessions from "./checks/browser-sessions.mjs";
import orgOverview from "./checks/org-overview.mjs";
import dialogs from "./checks/dialogs.mjs";
import fingerprints from "./checks/fingerprints.mjs";
import names from "./checks/names.mjs";

const checks = {
    layout,
    overview,
    frames,
    "org-frame": orgFrame,
    "org-sections": orgSections,
    "org-pages": orgPages,
    "finding-detail": findingDetail,
    columns,
    "row-actions": rowActions,
    "record-tabs": recordTabs,
    "record-details": recordDetails,
    ledgers,
    mobile,
    pickers,
    graph,
    derivation,
    stress,
    timeline,
    keyboard,
    history,
    tabs,
    "terminal-colors": terminalColors,
    "model-fallback": modelFallback,
    "internal-session": internalSession,
    documents,
    sidebar,
    settings,
    "settings-edges": settingsEdges,
    notifications,
    "settings-panes": settingsPanes,
    "team-sessions": teamSessions,
    recon,
    expkit,
    "browser-sessions": browserSessions,
    "org-overview": orgOverview,
    dialogs,
    fingerprints,
    names,
};
const only = process.env.ONLY ? process.env.ONLY.split(",") : null;
for (const name of only ?? [])
    if (!checks[name]) throw Error(`no check named ${name}: ${Object.keys(checks).join(", ")}`);

try {
    const page = await openPage();
    for (const [name, check] of Object.entries(checks)) {
        if (only && !only.includes(name)) continue;
        const started = Date.now();
        try {
            await check(page);
        } catch (error) {
            console.error(`console check failed: ${name}`);
            throw error;
        }
        console.log(`console check ok: ${name} (${((Date.now() - started) / 1000).toFixed(1)}s)`);
    }
} finally {
    const exited = new Promise((r) => chrome.once("exit", r));
    chrome.kill();
    await exited;
    server.close();
    await rm(profile, { recursive: true, force: true, maxRetries: 5 });
}
