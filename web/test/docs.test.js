import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { guides } from '../src/guides.js'
import { repo } from '../src/links.js'

const dist = new URL('../dist/', import.meta.url)
const routes = ['/docs/', ...guides.map(slug => '/docs/' + slug + '/')]
const features = ['/use-cases/', '/changelog/', '/alpha/']
const pages = new Map(['/', ...features, ...routes].map(route => [
  route, readFileSync(new URL(route.slice(1) + 'index.html', dist), 'utf8'),
]))

const site = process.env.SITE_URL && new URL(process.env.SITE_URL).origin
const read = name => readFileSync(new URL(name, dist), 'utf8')

test('pages have distinct descriptions, social metadata and structured data', () => {
  const descriptions = new Set()
  const image = readFileSync(new URL('lantern-social.png', dist))
  assert.equal(image.readUInt32BE(16), 1200)
  assert.equal(image.readUInt32BE(20), 630)
  for (const [route, html] of pages) {
    const description = html.match(/<meta name="description" content="([^"]+)"/)?.[1]
    assert.ok(description && !descriptions.has(description), route)
    descriptions.add(description)
    for (const field of ['og:title', 'og:description', 'twitter:card', 'twitter:title', 'twitter:description']) {
      assert.equal(html.split('="' + field + '"').length, 2, route + ' ' + field)
    }
    const schema = JSON.parse(html.match(/<script type="application\/ld\+json">(.+?)<\/script>/)[1])
    const expected = route === '/' ? 'SoftwareSourceCode' : routes.includes(route) ? 'TechArticle' : 'WebPage'
    assert.equal(schema['@type'], expected)
    if (site) {
      assert.equal(schema.url, site + route)
      assert.ok(html.includes('rel="canonical" href="' + site + route + '"'), route)
      assert.ok(html.includes('property="og:url" content="' + site + route + '"'), route)
      for (const field of ['og:image', 'twitter:image']) {
        assert.ok(html.includes('="' + field + '" content="' + site + '/lantern-social.png"'), route)
      }
      assert.doesNotMatch(html, /content="noindex"/)
    } else {
      assert.match(html, /content="noindex"/)
      assert.doesNotMatch(html, /rel="canonical"/)
    }
  }
})

test('robots and sitemap include only public routes', () => {
  const missing = read('404.html')
  assert.match(missing, /content="noindex"/)
  assert.doesNotMatch(missing, /rel="canonical"|application\/ld\+json/)
  const robots = read('robots.txt')
  if (!site) return assert.doesNotMatch(robots, /Sitemap:/)
  assert.ok(robots.includes('Sitemap: ' + site + '/sitemap-index.xml'))
  assert.ok(read('sitemap-index.xml').includes(site + '/sitemap-0.xml'))
  const urls = [...read('sitemap-0.xml').matchAll(/<loc>([^<]+)<\/loc>/g)].map(match => match[1])
  assert.deepEqual(urls.sort(), [...pages.keys()].map(route => site + route).sort())
})

test('the landing page links to searchable, pre-rendered guides', () => {
  assert.match(pages.get('/'), /href="\/docs\/"/)
  const index = JSON.parse(readFileSync(new URL('pagefind/pagefind-entry.json', dist)))
  assert.equal(index.languages.en.page_count, routes.length + features.length)
  for (const route of [...routes, ...features]) {
    const html = pages.get(route)
    assert.match(html, /<main\b[^>]*\bdata-pagefind-body\b/, route)
    assert.equal(html.match(/<h1\b/g)?.length, 1, route)
    assert.ok(pages.get('/docs/').includes('href="' + route + '"'), route)
    if (features.includes(route)) {
      assert.ok(pages.get('/').includes('href="' + route + '"'), route)
      assert.match(html, /aria-current="page"/)
    }
  }
})

test('the trial links to the newest changelog release and the feedback forms', () => {
  const alpha = pages.get('/alpha/')
  const latest = pages.get('/changelog/').match(/href="([^"]+\/releases\/tag\/v[^"]+)"/)?.[1]
  assert.ok(latest && alpha.includes('href="' + latest + '"'))
  for (const form of ['onboarding_feedback', 'feature_request', 'bug_report']) {
    assert.ok(alpha.includes(repo + '/issues/new?template=' + form + '.yml'))
  }
  assert.ok(alpha.includes(repo + '/security/advisories/new'))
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
