// - the console's pages (overview, an organization's workspace, settings) keep one main surface that reaches the window bottom (the
//   workspace ends with it, the others scroll as a whole) and never overflow the page horizontally, at desktop, narrow and mobile widths; the workspace's right region opens at 320px,
//   hides below lg without losing its open state and comes back;
// - with nothing stored the console is in the ink theme with the system interface font, interface and code text at 14px, and
//   Appearance offers the interface theme to pick;
import assert from "node:assert/strict";

export default async function ({ evaluate, wait, open, resize, checkLayout, toggleFiles, routes }) {
    for (const [page, route] of routes) {
        await open(route);
        const fill = page === "workspace";
        await checkLayout(page, { fill });
        if (page === "settings") {
            // A fresh browser (nothing stored) opens in ink, and Appearance offers the interface theme picker
            assert.deepEqual(
                await evaluate(
                    `[localStorage.getItem("ocellus-theme"),document.documentElement.dataset.theme,document.documentElement.dataset.themeKind]`,
                ),
                [null, "ink", "dark"],
                "with nothing stored the console is in the ink theme",
            );
            assert.deepEqual(
                await evaluate(
                    `(()=>{const s=getComputedStyle(document.documentElement),b=getComputedStyle(document.body);return [localStorage.getItem("ocellus-typography"),b.fontFamily.split(",")[0].trim(),b.fontSize,s.getPropertyValue("--text-code").trim()]})()`,
                ),
                [null, "system-ui", "14px", "14px"],
                "with nothing stored the interface uses the system font, interface and code text at 14px",
            );
            assert.deepEqual(
                await evaluate(
                    `[...document.querySelectorAll('[data-main-surface] h1,[data-main-surface] h2,[data-main-surface] h3')].filter((h)=>h.getClientRects().length>0).map((h)=>h.textContent.trim()).filter((s)=>s==="Theme")`,
                ),
                ["Theme"],
                "Appearance offers the interface theme to pick",
            );
            // The theme and code theme pickers are the shared single-choice tiles (a radio group each, one tile checked)
            assert.deepEqual(
                await evaluate(
                    `[...document.querySelectorAll('[data-main-surface] [role=radiogroup][data-choice-group="tiles"]')].filter((g)=>g.getClientRects().length>0).map((g)=>[g.getAttribute('aria-label'),g.querySelectorAll('[role=radio][aria-checked="true"]').length,g.querySelectorAll('[role=radio]').length>1])`,
                ),
                [
                    ["Theme", 1, true],
                    ["Code theme", 1, true],
                ],
                "Appearance's theme and code theme pickers are single-choice tiles with the current one checked",
            );
        }
        if (page !== "workspace") continue;
        await toggleFiles();
        await checkLayout(`${page}, right region open`, { rightOpen: true, fill });
        // Below lg the right pane disappears without losing its open state; growing back restores the 320px pane.
        await resize(900, 800);
        await checkLayout(`narrow ${page}, right region hidden`, { fill });
        await resize(1440, 900);
        await checkLayout(`${page}, right region restored after resize`, { rightOpen: true, fill });
        await toggleFiles();
        await checkLayout(`${page}, right region closed`, { fill });
    }
    for (const [page, route] of routes) {
        await resize(900, 800);
        await open(route);
        await checkLayout(`narrow ${page}`, { fill: page === "workspace" });
        await resize(390, 844, true);
        await open(route);
        await checkLayout(`mobile ${page}`, { fill: page === "workspace" });
    }
    await resize(1440, 900);
}
