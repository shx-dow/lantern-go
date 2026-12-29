# Lantern landing page

Use Node.js 24 and npm from this directory.

```sh
npm ci --ignore-scripts
npm run dev
```

Run `npm run build` to generate the static site in `dist/` and
`npm run preview` to serve that build locally. Deploy the contents of
`dist/` at the site root. No application server is required.

Astro assembles the page in `src/pages/index.astro`. The React components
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
