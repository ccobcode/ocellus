// - an organization's recon (the form Role ocellus:recon): the recon page's head starts it through a dialog that says what it
//   does (nothing starts before it is confirmed, its note is the input) and stops it while it runs; the running form shows the
//   hosts handed in as they arrive (on one line, IP or domain), the review greys the hosts already registered in the organization and leaves them
//   unselectable, submitting sends the selected hosts in one batch registration and then archives the form; every state is
//   the same status line (its eye in the rows' lead column, its words where the rows' words start), a failed recon starts
//   again from the page head; no session id or link shows outside developer mode.
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { recon, reconForm, reconFrame, reconItems } from "../fixtures/ocellus.mjs";
import { iso } from "../fixtures/runtime.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open }) {
    // An organization's recon (@docs/internals/recon.md): the form Role ocellus:recon from idle to registered hosts
    const ORG = "/organizations/101/recon";
    const band = (state) => `!!document.querySelector('[data-main-surface] [data-recon="${state}"]')`;
    // Nothing about the recon's session shows outside developer mode: no link into it, no session id
    // The status line and the rows under it share two columns: the eye centred over the rows' leads, the words where theirs start
    const columns = async (state) =>
        assert.equal(
            await evaluate(`(()=>{const m=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
                    const box=(e)=>e.getBoundingClientRect();const s=m.querySelector('[data-recon-status]');
                    const lines=[[s.children[0],s.children[1]],...[...m.querySelectorAll('[data-recon-row] [data-list-line-trigger]')].map((t)=>{
                        const k=[...t.children].filter((c)=>c.tagName==='SPAN');return [k.find((c)=>c.hasAttribute('aria-hidden')),k.find((c)=>!c.hasAttribute('aria-hidden'))]})];
                    return new Set(lines.map(([lead,body])=>Math.round(box(lead).left+box(lead).width/2)+'/'+Math.round(box(body).left))).size})()`),
            1,
            `the recon (${state}) lines its status up with its rows`,
        );
    const noSession = async (state) =>
        assert.deepEqual(
            await evaluate(`(()=>{const m=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
                    return {links:m.querySelectorAll('a[href*="/sessions/1201"]').length,id:m.innerText.includes("1201")}})()`),
            { links: 0, id: false },
            `the recon (${state}) shows no session outside developer mode`,
        );
    recon.form = null;
    await open(ORG);
    await wait(band("idle"), "the recon band is idle without a form session");
    await noSession("idle");

    // Starting asks first: the page head's Start recon opens a dialog that says what the recon does; its note is the input
    const dialog = `document.querySelector('[role=dialog] [data-recon-dialog]')`;
    writes.length = 0;
    await evaluate(`document.querySelector('[data-main-surface] [data-recon-start]').click()`);
    await wait(`!!${dialog}`, "Start recon opens its dialog");
    assert.equal(writes.length, 0, "opening the start dialog starts nothing");
    await evaluate(
        `(()=>{const a=document.querySelector('[role=dialog] textarea');a.focus();document.execCommand("insertText",false,"focus on payment")})()`,
    );
    await evaluate(`document.querySelector('[role=dialog] button[type=submit]').click()`);
    await wait(`${band("running")}&&!${dialog}`, "confirming the dialog runs the recon and closes the dialog");
    assert.deepEqual(
        writes.filter((w) => w.path === "/api/v1/agent/forms"),
        [
            {
                method: "POST",
                path: "/api/v1/agent/forms",
                body: { workspace_id: 101, role: "ocellus:recon", input: "focus on payment" },
            },
        ],
        "confirming starts the form session of ocellus:recon with the note as its input",
    );
    assert.deepEqual(
        await evaluate(
            `[!!document.querySelector('[data-main-surface] [data-recon-start]'),!!document.querySelector('[data-main-surface] [data-recon-stop]')]`,
        ),
        [false, true],
        "while the recon runs the page head stops it instead of starting one",
    );

    // Running: each FormAdd in the session's stream brings the hosts handed in so far, newest first
    const rows = `[...document.querySelectorAll('[data-main-surface] [data-recon] [data-recon-row]')].map((r)=>r.querySelector('code').textContent)`;
    await wait(`${rows}.length===0`, "a fresh recon lists no hosts yet");
    for (let i = 0; i < 100 && recon.streams.size === 0; i++) await sleep(100);
    assert.ok(recon.streams.size > 0, "the running recon follows its session's stream");
    for (const shown of [2, 5]) {
        recon.shown = shown;
        reconFrame();
        await wait(
            `${rows}.length===${shown}&&document.querySelector('[data-main-surface] [data-recon-found]').getAttribute('data-recon-found')==="${shown}"`,
            `the running recon shows the ${shown} hosts handed in`,
        );
    }
    assert.deepEqual(
        await evaluate(rows),
        reconItems.map((it) => it.target).reverse(),
        "the running recon lists the newest host first",
    );
    const targets = await evaluate(
        `[...document.querySelectorAll('[data-main-surface] [data-recon] [data-recon-row] code')].map((c)=>Math.round(c.getBoundingClientRect().left))`,
    );
    assert.equal(new Set(targets).size, 1, `the running recon's hosts start on one line, IP or domain (${targets})`);
    await noSession("running");
    await columns("running");

    // Review: the hosts already registered in the organization are greyed and cannot be selected; the rest start selected
    recon.form = reconForm("done", { ended_at: iso });
    await open(ORG);
    await wait(band("review"), "a finished recon opens its review");
    await noSession("review");
    await columns("review");
    assert.deepEqual(
        await evaluate(
            `[!!document.querySelector('[data-main-surface] [data-recon-start]'),!!document.querySelector('[data-main-surface] [data-recon-stop]')]`,
        ),
        [false, false],
        "under review the page head neither starts nor stops a recon (the form's foot registers or discards)",
    );
    const review = `(()=>{const m=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            return [...m.querySelectorAll('[data-recon-row]')].map((r)=>({host:r.querySelector('code').textContent,
                exists:r.hasAttribute('data-recon-exists'),picked:r.hasAttribute('data-recon-picked'),
                selectable:!!r.querySelector('input[type=checkbox]')}))})()`;
    const before = await evaluate(review);
    assert.deepEqual(
        before.filter((r) => r.exists).map((r) => [r.host, r.selectable, r.picked]),
        [
            ["www.example.test", false, false],
            ["203.0.113.10", false, false],
        ],
        "hosts already registered in the organization are greyed and cannot be selected",
    );
    assert.ok(
        before.filter((r) => !r.exists).every((r) => r.picked && r.selectable),
        "every new host starts selected",
    );
    // Untick one new host; clicking an already registered host changes nothing
    const rowOf = (host) =>
        `[...document.querySelectorAll('[data-main-surface] [data-recon-row]')].find((r)=>r.querySelector('code').textContent===${JSON.stringify(host)})`;
    await evaluate(`${rowOf("pay.example.test")}.querySelector('label').click()`);
    await evaluate(`${rowOf("www.example.test")}.querySelector('[data-list-line-trigger]').click()`);
    await wait(`!${rowOf("pay.example.test")}.hasAttribute('data-recon-picked')`, "unticking a host");
    writes.length = 0;
    await evaluate(`document.querySelector('[data-main-surface] [data-recon-foot] button:last-child').click()`);
    await wait(band("idle"), "the recon is idle again after a successful registration");
    assert.deepEqual(
        writes.map((w) => [w.method, w.path, w.body]),
        [
            [
                "POST",
                "/api/v1/hosts",
                {
                    organization_id: 101,
                    items: [
                        { target: "api.example.test", remark: "crt.sh: SAN of a certificate issued 2026-03" },
                        {
                            target: "203.0.113.42",
                            origin_of: "pay.example.test",
                            remark: "origin: direct TLS on 443 serves pay.example.test",
                        },
                    ],
                },
            ],
            ["PATCH", "/api/v1/agent/sessions/1201", { archived: true }],
        ],
        "submitting registers only the selected new hosts in one batch, then archives the recon's session",
    );

    // Failed without hosts: its status line with the reason, and the band head starts the recon again
    recon.form = reconForm("failed", { ended_at: iso, error: "model provider unavailable" });
    recon.shown = 0;
    await open(ORG);
    await wait(band("failed"), "a failed recon shows its status line");
    await noSession("failed");
    assert.deepEqual(
        await evaluate(`(()=>{const m=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
                const f=m.querySelector('[data-recon="failed"]');
                return {lines:f.querySelectorAll('[data-recon-status]').length,children:f.children.length,
                    reason:f.querySelector('[data-recon-status]').innerText.includes("model provider unavailable")}})()`),
        { lines: 1, children: 1, reason: true },
        "a failed recon is one status line that gives the reason",
    );
    writes.length = 0;
    await evaluate(`document.querySelector('[data-main-surface] [data-recon-start]').click()`);
    await wait(`!!${dialog}`, "starting again after a failure opens the dialog");
    await evaluate(`document.querySelector('[role=dialog] button[type=submit]').click()`);
    await wait(band("running"), "retrying a failed recon runs it again");
    assert.equal(
        writes.filter((w) => w.method === "POST" && w.path === "/api/v1/agent/forms").length,
        1,
        "retry starts one new form session",
    );
    recon.form = null;
}
