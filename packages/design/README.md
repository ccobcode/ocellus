# Ocellus Design

The shared design system (`@ocellus/design`) of the console (`apps/web`) and plugin frontends (`plugins/motive/web`). Consumers import the TypeScript sources directly; the package has no build step.

- `styles/`: paper-and-ink semantic color tokens (`tokens.css`, `themes/*.css`), the Tailwind CSS v4 preset (`preset.css`) and the etched base styles (`base.css`, which imports `tokens.css`, `preset.css` and `markdown.css` and holds the band rhythm of `Bands` and `BandColumns`).
- `src/`: UI primitives (Radix `ui/*`) and etched components (`Bands`, `Band`, `BandColumns`, `BandEmpty`, `Readout`, `EyeGauge`, `DataTable`, `PageHeader`, `LedgerLayout` (the one toolbar layout of every list page), `Markdown` and more); the exports of `src/index.ts` are the full list. A page's sections follow the band and empty-row rules in `@docs/internals/console.md#分段与空态`; which control a choice takes (`ChoiceGroup` and `CheckGroup` as a list or tiles, `Tabs`, `Segmented`, `SwitchField`) follows the shape of the decision, see `@docs/internals/console.md#视觉`.
- `<DesignProvider>` supplies the host's locale, translations, link component, router, code highlighting and code icons; components make no API requests of their own.
- `runtime/`: browser ESM shims served at `/plugin-runtime/*`. Plugin bundles keep `react`, `react/jsx-runtime`, `sonner`, `@ocellus/design` and `@ocellus/runtime` as bare imports; the console's import map points them at these shims, which read the console's singletons from `globalThis.__OCELLUS_SHARED__`. The console's `vite.config.ts` generates `design.js` from the value exports of `src/index.ts`.

## Check

```bash
pnpm -C packages/design typecheck
```
