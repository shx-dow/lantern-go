import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { guides } from '../src/guides.js'

const dist = new URL('../dist/', import.meta.url)
const routes = ['/docs/', ...guides.map(slug => '/docs/' + slug + '/')]
const pages = new Map(['/', ...routes].map(route => [
  route, readFileSync(new URL(route.slice(1) + 'index.html', dist), 'utf8'),
]))

test('the landing page links to searchable, pre-rendered guides', () => {
  assert.match(pages.get('/'), /href="\/docs\/"/)
  const index = JSON.parse(readFileSync(new URL('pagefind/pagefind-entry.json', dist)))
  assert.equal(index.languages.en.page_count, routes.length)
  for (const route of routes) {
    const html = pages.get(route)
    assert.match(html, /<main data-pagefind-body/, route)
    assert.equal(html.match(/<h1\b/g)?.length, 1, route)
    assert.ok(pages.get('/docs/').includes('href="' + route + '"'), route)
  }
})

test('internal links and heading fragments resolve in the built site', () => {
  for (const [route, html] of pages) {
    const origin = 'https://lantern.test'
    for (const [, href] of html.matchAll(/<a\b[^>]*\bhref="([^"]+)"/g)) {
      const url = new URL(href, origin + route)
      if (url.origin !== origin) continue
      const target = pages.get(url.pathname)
      const message = route + ' links to ' + href
      assert.ok(target, message)
      if (url.hash) {
        const id = decodeURIComponent(url.hash.slice(1))
        assert.ok(target.includes('id="' + id + '"'), message)
      }
    }
  }
})
