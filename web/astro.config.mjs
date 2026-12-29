import { defineConfig } from 'astro/config'
import react from '@astrojs/react'
import starlight from '@astrojs/starlight'
import { unified } from '@astrojs/markdown-remark'
import { groups, guideLinks } from './src/guides.js'
import { repo } from './src/links.js'

export default defineConfig({
  markdown: { processor: unified({ remarkPlugins: [guideLinks] }) },
  integrations: [
    react(),
    starlight({
      title: 'Lantern',
      favicon: '/lantern.svg',
      social: [{ icon: 'github', label: 'GitHub', href: repo }],
      customCss: ['./src/docs.css'],
      sidebar: [
        { label: 'Overview', slug: 'docs' },
        ...groups.map(({ label, items }) => ({
          label,
          items: Object.entries(items).map(([slug, label]) => ({ slug: 'docs/' + slug, label })),
        })),
      ],
    }),
  ],
})
