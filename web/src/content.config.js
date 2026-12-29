import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { defineCollection } from 'astro:content'
import { docsSchema } from '@astrojs/starlight/schema'
import { guides } from './guides.js'
import { descriptions } from './descriptions.js'

const docs = defineCollection({
  schema: docsSchema(),
  loader: {
    name: 'lantern-guides',
    async load({ config, store, parseData, renderMarkdown, watcher }) {
      const files = new Map([['docs', new URL('src/overview.md', config.root)]])
      for (const slug of guides) {
        files.set('docs/' + slug, new URL('../docs/' + slug + '.md', config.root))
      }

      async function loadGuide(id, fileURL) {
        const source = await readFile(fileURL, 'utf8')
        const heading = /^# (.+)\r?\n/.exec(source)
        if (!heading) throw new Error('Missing page title in ' + fileURL)
        const body = source.slice(heading[0].length)
        const data = await parseData({ id, data: { title: heading[1], description: descriptions[id] } })
        const rendered = await renderMarkdown(body, { fileURL })
        store.set({ id, data, body, rendered })
      }

      store.clear()
      for (const [id, file] of files) await loadGuide(id, file)
      if (watcher) {
        const paths = new Map([...files].map(([id, file]) => [fileURLToPath(file), id]))
        watcher.add([...paths.keys()])
        watcher.on('change', path => {
          const id = paths.get(path)
          if (id) return loadGuide(id, files.get(id))
        })
      }
    },
  },
})

export const collections = { docs }
