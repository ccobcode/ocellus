// - browser sessions (/browser-sessions): the ledger's search sits in the page header, status tabs on the left of the filter
//   row and the organization select on its right; its organization column links the organization; a row offers only what
//   it can take (a closed session neither opens nor acts, a hibernated one has no Hibernate); an open session reads done; the
//   open button says it opens a browser session and neither its dialog nor the service health shows a Playwright option name
//   or a memory figure. A takeover (/organizations/<id>/browser-sessions/<id>) is a page of the organization that fills the
//   window: the browser's tabs, its address bar with the session's facts (who is in control among them) behind its info
//   button, and the screen;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { browserReads } from "../fixtures/ocellus.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open, press }) {
    // The browser sessions ledger: a row offers only what its state allows, its organization is a link, an open session reads
    // done, the service health counts open sessions and running organization containers against their limit, and neither the
    // open dialog nor the service health shows Playwright option names or memory figures
    {
        const main = `([...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0))`;
        await open("/browser-sessions");
        await wait(
            `${main}?.querySelectorAll('[data-table] tbody tr').length === 3`,
            "the browser sessions ledger lists the three sessions",
        );
        const rows = await evaluate(`(async()=>{
            const out={};
            for(const row of ${main}.querySelectorAll('[data-table] tbody tr')){
                const id=row.querySelector('a[href*="/browser-sessions/"]')?.getAttribute("href")??row.querySelector('[data-title]')?.title.match(/^#(\\d+)/)?.[1];
                const cell=row.querySelector('[data-row-actions]');
                const inline=cell?[...cell.querySelectorAll('a,button:not([aria-label="More"])')].map((b)=>b.textContent.trim()):[];
                const more=cell?.querySelector('button[aria-label="More"]');
                let menu=[];
                if(more){
                    more.dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
                    for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
                    menu=[...document.querySelectorAll('[role=menu] [role=menuitem]')].map((e)=>e.textContent.trim());
                    document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
                    for(let i=0;i<40&&document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
                }
                out[id]={
                    organization:row.querySelector('[data-organization-cell]')?.getAttribute("href")??null,
                    done:!!row.querySelector('.bg-success-solid'),
                    inline,menu,
                };
            }
            return out;
        })()`);
        assert.deepEqual(
            rows,
            {
                "/organizations/101/browser-sessions/41": {
                    organization: "/organizations/101/browser-sessions",
                    done: true,
                    inline: ["Take Over"],
                    menu: ["Hibernate", "Close"],
                },
                "/organizations/101/browser-sessions/42": {
                    organization: "/organizations/101/browser-sessions",
                    done: false,
                    inline: ["Take Over"],
                    menu: ["Close"],
                },
                43: { organization: "/organizations/101/browser-sessions", done: false, inline: [], menu: [] },
            },
            `/browser-sessions: each row's organization links its browsers section, an open session reads done, a row offers only what its state allows (${JSON.stringify(rows)})`,
        );
        const text = await evaluate(`${main}.innerText`);
        assert.ok(
            text.includes("Open Browser Session") && !text.includes("New Session") && !/\bMB\b/.test(text),
            "the ledger's open button says it opens a browser session and the service health shows no memory figure",
        );
        assert.ok(
            text.includes("1 open, 1/4 containers"),
            `the service health counts open sessions and organization containers (${JSON.stringify(text.slice(0, 400))})`,
        );
        await evaluate(
            `[...${main}.querySelectorAll('[data-page-header] button')].find((b)=>b.textContent.includes("Open Browser Session")).click()`,
        );
        await wait(`!!document.querySelector('[role=dialog]')`, "the open browser session dialog");
        const dialog = await evaluate(`document.querySelector('[role=dialog]').innerText`);
        assert.ok(
            dialog.includes("User Agent") && !/userAgent|timezoneId|viewport\.|locale\b/.test(dialog),
            `the open dialog names its options plainly (${JSON.stringify(dialog)})`,
        );
        await press("Escape", "Escape", 27);
        await wait(`!document.querySelector('[role=dialog]')`, "the open dialog closes");
    }

    // Taking over a browser session is a page, not a dialog: its title in the ledger opens it under its organization, and the
    // page fills the window as a browser: its tabs, the address bar (the session's facts behind its info button), the
    // screen, the site's sidebar and breadcrumb around it. The page takes the takeover lease and draws the live stream (no
    // single-frame polling). On the screen a press, a drag and a release go out as three steps (moves queued behind a step
    // collapse into the latest), the wheel goes to the page, and the keyboard lands in the page once the screen was clicked:
    // text as text, keys and combos as presses. Leaving gives the lease back.
    {
        const main = `([...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0))`;
        await open("/browser-sessions");
        await wait(
            `!!${main}?.querySelector('tbody a[href="/organizations/101/browser-sessions/41"]')`,
            "the browser sessions ledger links a session's takeover",
        );
        writes.length = 0;
        browserReads.screens = 0;
        browserReads.streams = 0;
        await evaluate(`${main}.querySelector('tbody a[href="/organizations/101/browser-sessions/41"]').click()`);
        await wait(
            `location.pathname === "/organizations/101/browser-sessions/41" && !!document.querySelector('[data-browser-detail="41"] [data-browser-screen]') && !document.querySelector('[role=dialog]')`,
            "the takeover opens on its own page with its screen, not in a dialog",
        );
        await sleep(1500);
        assert.deepEqual(
            {
                lease:
                    writes.filter((w) => w.method === "POST" && w.path === "/api/v1/browser-sessions/41/lease").length >
                    0,
                streams: browserReads.streams,
                screens: browserReads.screens,
            },
            { lease: true, streams: 1, screens: 0 },
            "the takeover takes the lease and draws the live stream, without polling single frames",
        );
        assert.deepEqual(
            await evaluate(`(()=>{const m=${main};return {
                tabs:[...m.querySelectorAll('[data-browser-tab]')].map((t)=>[t.textContent.trim(),t.querySelector('[role=tab]').getAttribute('aria-selected')]),
                address:m.querySelector('[data-browser-address]').value,
                crumbs:[...document.querySelectorAll('[data-breadcrumb] li')].slice(-2).map((li)=>li.querySelector('a,[aria-current]').textContent.trim()),
                sidebar:[...document.querySelectorAll('[data-left-sidebar]')].some((e)=>e.getClientRects().length>0),
                fills:Math.round(m.getBoundingClientRect().bottom)===innerHeight-8&&document.scrollingElement.scrollHeight<=innerHeight,
            }})()`),
            {
                tabs: [
                    ["portal.example.test", "false"],
                    ["Portal sign-in", "true"],
                ],
                address: "https://portal.example.test/login",
                crumbs: ["Browsers", "portal"],
                sidebar: true,
                fills: true,
            },
            "the takeover is a browser that fills the window under the site's frame: its tabs, its address and its breadcrumb",
        );
        await evaluate(`${main}.querySelector('[data-browser-info]').click()`);
        await wait(
            `document.querySelector('[data-browser-facts]')?.innerText.includes("Workspace A") && document.querySelector('[data-browser-facts]').innerText.includes("sid, csrf") && document.querySelector('[data-browser-facts]').innerText.includes("tester")`,
            "the session's facts sit behind the address bar's info button: who is in control, its organization and cookies",
        );
        await press("Escape", "Escape", 27);
        const steps = () =>
            writes
                .filter((w) => w.path === "/api/v1/browser-sessions/41/input")
                .map(({ body: { tab_id, quality, ...b } }) => b);
        writes.length = 0;
        // Press at a quarter, drag through the middle to six tenths, release at three quarters of the screen
        await evaluate(`(()=>{const img=${main}.querySelector('[data-browser-screen]');const r=img.getBoundingClientRect();
            const at=(f)=>({clientX:r.left+r.width*f,clientY:r.top+r.height*f,bubbles:true,cancelable:true,detail:1});
            img.dispatchEvent(new MouseEvent('mousedown',{...at(0.25),button:0}));
            window.dispatchEvent(new MouseEvent('mousemove',at(0.5)));
            window.dispatchEvent(new MouseEvent('mousemove',at(0.6)));
            window.dispatchEvent(new MouseEvent('mouseup',{...at(0.75),button:0}));})()`);
        await wait(
            `document.activeElement?.hasAttribute('data-browser-keys')`,
            "pressing on the screen hands it the keyboard",
        );
        await sleep(400);
        const drag = steps();
        // Page coordinates within a pixel (the synthetic events land on whole pixels of a fractional box)
        const near = (b, want) =>
            Object.entries(want).every(([k, v]) => (typeof v === "number" ? Math.abs(b?.[k] - v) <= 1 : b?.[k] === v));
        assert.deepEqual(
            [
                near(drag[0], { kind: "down", x: 320, y: 200, button: "left", double: false }),
                near(drag.at(-2), { kind: "move", x: 768, y: 480 }),
                near(drag.at(-1), { kind: "up", x: 960, y: 600, button: "left", double: false }),
                drag.slice(1, -1).every((b) => b.kind === "move"),
            ],
            [true, true, true, true],
            `a drag on the screen is a press, moves (the latest one last) and a release, in page coordinates (${JSON.stringify(drag)})`,
        );
        writes.length = 0;
        await evaluate(`(()=>{const k=document.querySelector('[data-browser-keys]');
            k.value='hi';k.dispatchEvent(new InputEvent('input',{bubbles:true,data:'hi',inputType:'insertText'}));
            k.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));
            k.dispatchEvent(new KeyboardEvent('keydown',{key:'a',metaKey:true,bubbles:true,cancelable:true}));
            const img=${main}.querySelector('[data-browser-screen]');const r=img.getBoundingClientRect();
            img.dispatchEvent(new WheelEvent('wheel',{clientX:r.left+r.width/2,clientY:r.top+r.height/2,deltaY:120,bubbles:true,cancelable:true}));})()`);
        await sleep(400);
        const typed = steps();
        assert.deepEqual(
            [
                typed.length,
                near(typed[0], { kind: "type", text: "hi" }),
                near(typed[1], { kind: "key", key: "Enter" }),
                near(typed[2], { kind: "key", key: "Meta+A" }),
                near(typed[3], { kind: "wheel", x: 640, y: 400, dx: 0, dy: 120 }),
            ],
            [4, true, true, true, true],
            `typed text goes in as text, keys and combos as presses, the wheel scrolls the page (${JSON.stringify(typed)})`,
        );
        writes.length = 0;
        await evaluate(`document.querySelector('[data-browser-tab="t1"] [role=tab]').click()`);
        await evaluate(`(()=>{const a=${main}.querySelector('[data-browser-address]');a.focus();
            Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(a,'https://portal.example.test/admin');
            a.dispatchEvent(new Event('input',{bubbles:true}));a.form.requestSubmit();})()`);
        await sleep(400);
        assert.deepEqual(
            steps(),
            [
                { kind: "tab_switch", target_tab_id: "t1" },
                { kind: "navigate", url: "https://portal.example.test/admin" },
            ],
            "a tab switches to it and the address bar navigates",
        );
        writes.length = 0;
        await evaluate(`history.back()`);
        await wait(`location.pathname === "/browser-sessions"`, "Back leaves the takeover for the ledger");
        await sleep(300);
        assert.ok(
            writes.some((w) => w.method === "DELETE" && w.path === "/api/v1/browser-sessions/41/lease"),
            "leaving the takeover gives the lease back",
        );
    }
}
