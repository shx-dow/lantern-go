import { visit } from 'unist-util-visit'
import { repo } from './links.js'

// Only publish reader-facing guides. Lab reports and source files stay on GitHub.
export const groups = [
  { label: 'Get started', items: {
    installation: 'Installation',
    quickstart: 'Pair and read a file',
    agents: 'AI agents and MCP',
  } },
  { label: 'Use Lantern', items: {
    transfers: 'File transfers',
    permissions: 'Access and permissions',
    configuration: 'Configuration',
    troubleshooting: 'Troubleshooting',
  } },
  { label: 'Reference', items: {
    cli: 'CLI commands',
    'daemon-api': 'HTTP API',
    networking: 'Networking',
    'dual-stack': 'IPv4 and IPv6',
  } },
  { label: 'Alpha.9', items: {
    'alpha-testing': 'Ten-minute trial',
    'alpha9-upgrade': 'Upgrade and rollback',
    'alpha9-release-notes': 'Release notes',
  } },
]

export const guides = groups.flatMap(group => Object.keys(group.items))

// Resolve links from the original Markdown location, including release notes
// that use absolute GitHub URLs. Leave examples in code blocks untouched.
export function guideLinks() {
  const base = repo + '/blob/main/docs/'
  return tree => visit(tree, ['link', 'definition', 'image'], node => {
    if (/^[#/?]/.test(node.url)) return
    const url = new URL(node.url, base)
    if (url.href.startsWith(base) && url.pathname.endsWith('.md')) {
      const slug = url.pathname.split('/').pop().slice(0, -3)
      if (guides.includes(slug)) {
        node.url = '/docs/' + slug + '/' + url.search + url.hash
        return
      }
    }
    node.url = url.href
  })
}
