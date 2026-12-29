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
