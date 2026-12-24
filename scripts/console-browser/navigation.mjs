// Helpers the page hierarchy checks share: going somewhere by a link of the page, and an organization section's ledger.

/** The navigation helpers of a check. */
export function navigation({ evaluate, wait }) {
    // Every way from page to page is a link: a step of the browser's history in the same document
    const go = async (what, act, arrived) => {
        await evaluate(`(window.__sameDocument=true,0)`);
        await act();
        await wait(`(${arrived})&&window.__sameDocument===true`, what);
    };
    const click = (selector) => () =>
        evaluate(
            `[...document.querySelectorAll(${JSON.stringify(selector)})].find((e)=>e.getClientRects().length>0).click()`,
        );
    // A section of organization 101: the organization's tab that holds it, then the page's link to it
    const section = async (tab, page = tab) => {
        const at = (kind) =>
            `location.pathname==="/organizations/101/${kind}"&&!!document.querySelector('[data-organization-tab="${kind}"]')`;
        await go(
            `an organization's ${tab} tab`,
            click(`[data-frame-tabs] a[href="/organizations/101/${tab}"]`),
            at(tab),
        );
        if (page !== tab)
            await go(
                `an organization's ${page} from the ${tab} tab's links`,
                click(`[data-section-tabs] a[href="/organizations/101/${page}"]`),
                at(page),
            );
    };
    // The ledger is as long as its rows and scrolls with the page: no box between it and the document scrolls down
    const orgLedger = (kind) =>
        evaluate(`(()=>{
                const table=document.querySelector('[data-organization-tab] [data-table]');
                let nested=0;
                for(let e=table;e&&e!==document.body;e=e.parentElement)
                    if(/auto|scroll/.test(getComputedStyle(e).overflowY)&&e.scrollHeight>e.clientHeight+1)nested++;
                return {
                    heads:[...table.querySelectorAll('thead th')].map((h)=>h.textContent.trim()),
                    orgs:table.querySelectorAll('[data-organization-cell]').length,
                    rows:[...new Set([...table.querySelectorAll('tbody a[href^="/organizations/101/${kind}/"]')].map((a)=>a.getAttribute('href')))].sort(),
                    nested,
                };
            })()`);
    return { go, click, section, orgLedger };
}
