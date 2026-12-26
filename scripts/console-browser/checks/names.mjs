// - a reference to another record names it: the source organization and finding of the rule intakes, the session that asked for
//   a survey or whose request failed, the organization of a workspace container; the record's number is only its hover;
// - the breadcrumb of a record's page ends in its title, as the window does, inside an organization and outside it.
import assert from "node:assert/strict";
import { fixture, ruleLab } from "../fixtures/ocellus.mjs";

const main = `[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0)`;
/** What the page shows, with the hover of its title cells and of the running organizations (what they cut is only there). */
const said = `[${main}?.innerText ?? "", ...(${main}?.querySelectorAll('[data-title],[data-running-where]') ?? [])].map((e)=>typeof e === "string" ? e : e.title).join("\\n")`;
/** "Org #21", "Finding #501", "#1011": a number standing in for a record's name. */
const NUMBERED = /(?:Org|Organization|Workspace|Session|Finding|组织|工作空间|会话|漏洞) ?#\d+/;

export default async function ({ evaluate, wait, open, WS }) {
    fixture.containers = [
        {
            id: "c0ffee",
            names: ["ocellus-ws-101"],
            image: "ocellus-sandbox:latest",
            state: "running",
            status: "Up 2 hours",
            created: 1764300000,
        },
    ];
    fixture.runningIn = [ruleLab.id];
    const pages = [
        ["/overview", ["Workspace A", ruleLab.name]],
        ["/expkit/intakes?scope=all", ["Workspace A", "SQL injection in search"]],
        ["/fingerprints/intakes?scope=all", ["Workspace A"]],
        ["/surveys", ["Workspace A", "Console checks"]],
        ["/surveys/7101", ["Workspace A", "Console checks"]],
        ["/settings/failed-requests", ["Console checks"]],
        ["/docker?tab=containers", ["Workspace A"]],
    ];
    // One page of every kind of record
    const records = [
        `${WS}/findings/501`,
        `${WS}/resources/701`,
        `${WS}/surveys/7101`,
        `${WS}/probes/7201`,
        `${WS}/hosts/203.0.113.10`,
        `${WS}/browser-sessions/41`,
        "/assets/9001",
        "/fingerprints/301",
        "/expkit/sample-builtin-check",
    ];
    try {
        for (const [path, names] of pages) {
            await open(path);
            await wait(
                `${JSON.stringify(names)}.every((n) => ${said}.includes(n))`,
                `${path} names the records it refers to: ${names.join(", ")}`,
            );
            assert.doesNotMatch(await evaluate(said), NUMBERED, `${path} shows no record as a number`);
        }
        const last = `document.querySelector('[data-breadcrumb] [aria-current="page"]')?.textContent.trim()`;
        const untitled = [];
        for (const path of records) {
            await open(path);
            const heading = path.includes("/browser-sessions/")
                ? `document.querySelector('[data-browser-tab] [aria-selected="true"]')`
                : `${main}?.querySelector('[data-page-header] h1')`;
            await wait(`!!${heading}?.textContent.trim()&&!document.title.startsWith("#")`, `${path} has loaded`);
            const [crumb, title] = await evaluate(`[${last}, document.title]`);
            if (/^#?\d+$/.test(crumb) || !title.startsWith(`${crumb} · `)) untitled.push([path, crumb, title]);
        }
        assert.deepEqual(untitled, [], "the breadcrumb of a record ends in its title");
    } finally {
        fixture.containers = [];
        fixture.runningIn = [];
    }
}
