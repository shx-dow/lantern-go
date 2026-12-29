import { defineConfig } from 'astro/config'
import react from '@astrojs/react'
import starlight from '@astrojs/starlight'
import { unified } from '@astrojs/markdown-remark'
import { groups, guideLinks } from './src/guides.js'
import { repo } from './src/links.js'

const site = process.env.SITE_URL ? new URL(process.env.SITE_URL) : undefined
if (site && (site.protocol !== 'https:' || site.href !== site.origin + '/')) {
  throw new Error('SITE_URL must be an HTTPS origin without credentials, path, query or fragment.')
}

export default defineConfig({
  site: site?.origin,
  markdown: { processor: unified({ remarkPlugins: [guideLinks] }) },
  integrations: [
    react(),
    starlight({
      title: 'Lantern',
      components: { Head: './src/DocsHead.astro' },
      favicon: '/lantern.svg',
      social: [{ icon: 'github', label: 'GitHub', href: repo }],
      customCss: ['./src/docs.css'],
      sidebar: [
        { label: 'Overview', slug: 'docs' },
        ...groups.map(({ label, items }) => ({
          label,
          items: Object.entries(items).map(([slug, label]) => ({ slug: 'docs/' + slug, label })),
        })),
        { label: 'Explore Lantern', items: [
          { label: 'Use cases', link: '/use-cases/' },
          { label: 'Changelog', link: '/changelog/' },
          { label: 'Try the alpha', link: '/alpha/' },
        ] },
      ],
    }),
  ],
})
