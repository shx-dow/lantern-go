# Lantern landing page

Use Node.js 24 and npm from this directory.

```sh
npm ci --ignore-scripts
npm run dev
```

Run `npm run build` to generate the static site in `dist/` and
`npm run preview` to serve that build locally. Deploy the contents of
`dist/` at the site root. No application server is required.

The homepage, use cases, changelog and alpha trial share `src/SiteLayout.astro`.
The use cases reuse the CLI examples in `demos.json`. Match the example ID
to its explanation in `src/pages/use-cases.astro`. When publishing an alpha,
update the history in `src/pages/changelog.astro` and the trial links in
`src/pages/alpha.astro`.

Astro assembles the homepage in `src/pages/index.astro`. The React components
in `src/Sections.jsx` render at build time. The demo and quickstart
hydrate when they enter the viewport. The theme script reads the saved
palette before first paint.

After editing `demos.json` or `src/Quickstart.jsx`, run the CLI examples
from the repository root with `go test ./cmd/lantern -run TestLanding`.

## Documentation

Starlight serves the overview at `/docs/`. Edit `src/overview.md` for
that page and the repository's `docs/*.md` for individual guides.
Add a guide's filename without the extension to a group in
`src/guides.js`. The first Markdown heading supplies the page title.
Links between published guides stay on the site. Links to lab reports,
source files and repository policies open on GitHub.

Build from a checkout that includes both `web/` and `docs/`. Changes to
either directory should trigger a deployment. Run `npm run build` followed
by `npm test` to check internal links, heading fragments and search coverage.
Use `npm run preview` for Pagefind search, which needs the production index.

## Search engines and sharing

Set `SITE_URL` in the production build environment to the public HTTPS
origin, with no path. Astro uses it for canonical links, the sitemap,
`robots.txt`, social cards and structured data. Deploy at the domain root.
Leave it unset for local and preview builds. Those pages request
`noindex` and omit the sitemap and absolute sharing URLs. Crawlers can
still read the pages, so preview builds are public if hosted publicly.

Add a unique description to `src/descriptions.js` for each new guide.
The shared 1200 × 630 preview is `public/lantern-social.png`.
CI uses a reserved test domain to check the production output.
