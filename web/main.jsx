import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { ArrowUpRight, Check, Copy, Download, Plus, Laptop, Monitor, BookOpen } from 'lucide-react'
import '@fontsource-variable/inter/index.css'
import '@fontsource/ibm-plex-mono/latin-400.css'
import './style.css'
import logo from './lantern.svg'
import github from './github.svg'
import Transfer from './Transfer.jsx'
import Stack from './Stack.jsx'

const repo = 'https://github.com/shx-dow/lantern-go'
const docs = repo + '#readme'
function Header() {
  return <header>
    <div className="wrap bar">
      <a className="brand" href="./"><img src={logo} alt="" />Lantern</a>
      <nav>
        <a href="#features">Demo</a>
        <a href="#how">Quickstart</a>
        <a href={docs}>Docs <ArrowUpRight size={14}/></a>
      </nav>
      <a className="github" href={repo}><img src={github} alt="" />GitHub</a>
    </div>
  </header>
}

function Hero() {
  return <section className="hero">
    <div className="intro">
      <div className="eyebrow"><i/> Open source <b>/</b> Pre-alpha</div>
      <h1>Move files.<br/><span>Skip the cloud.</span></h1>
      <p>Transfer files directly between your devices with a single command or a request to your AI agent.</p>
      <div className="actions">
        <a className="primary" href={repo + '/releases'}><Download size={18}/> Download Lantern</a>
        <a className="secondary" href="#how"><BookOpen size={18}/> Quickstart</a>
      </div>
      <div className="platforms">macOS <b>·</b> Linux <b>·</b> Windows</div>
    </div>
    <div className="scene" aria-hidden="true">
      <Stack/>
      <div className="device laptop"><Laptop size={17}/> laptop <i/></div>
      <div className="device desktop"><Monitor size={16}/> desktop <i/></div>
    </div>
  </section>
}

function Command({ children }) {
  const [status, setStatus] = useState('')
  async function copy() {
    try {
      await navigator.clipboard.writeText(children)
      setStatus('Copied')
    } catch {
      setStatus('Select the command to copy it manually.')
    }
  }
  return <div className="command">
    <code>{children}</code>
    <button onClick={copy} onBlur={() => setStatus('')} aria-label={`Copy ${children}`} title="Copy command">
      {status === 'Copied' ? <Check/> : <Copy/>}
    </button>
    <small role="status">{status}</small>
  </div>
}

function Quickstart() {
  return <section id="how" className="split setup">
    <div>
      <h2>Your first transfer</h2>
      <p>Start with two devices online. In this example, the laptop shares a folder and the desktop fetches a file.</p>
      <a className="text-link" href={repo + '#install'}>Installation guide <ArrowUpRight/></a>
    </div>
    <ol>
      <li>
        <h3>Set up both devices</h3>
        <p>Install Lantern on both devices. On a fresh laptop, share the Share folder in your home directory.</p>
        <Command>lantern setup --shared-dirs "$HOME/Share"</Command>
        <p>Create <code>$HOME/Share/notes.md</code> on the laptop. On the desktop, run setup without sharing a folder.</p>
        <Command>lantern setup</Command>
        <p>Already configured? Plain setup reuses your settings. On the laptop, put <code>notes.md</code> in an existing shared folder. To add a folder, update <code>shared_dirs</code> in <code>lanternd.json</code> and restart the daemon.</p>
      </li>
      <li>
        <h3>Pair the desktop with the laptop</h3>
        <p>On the laptop, create a single-use invitation.</p>
        <Command>lantern pair</Command>
        <p>On the desktop, replace <code>&lt;invitation&gt;</code> with the invitation and run this within ten minutes.</p>
        <code className="template">lantern pair &lt;invitation&gt;</code>
      </li>
      <li>
        <h3>Fetch notes.md</h3>
        <p>On the desktop, use your laptop’s paired name in place of <code>laptop</code>. Lantern saves the file in the current folder.</p>
        <Command>lantern get laptop:notes.md</Command>
      </li>
    </ol>
  </section>
}

const questions = [
  ['Do both devices need to be online?', <>Yes. Lantern connects directly to the other device when you request a file. Nothing waits in cloud storage for a device to come back online.</>],
  ['What can a paired device access?', <>Pairing lets each device read files inside the folders the other device shares. To accept uploads, you must enable writes on the receiver and grant the sender read-write access.</>],
  ['How do I connect my AI agent?', <>After pairing, run <code>lantern mcp --print-config</code>. Paste the result into your MCP client’s server configuration and restart the client. <a href={repo + '#use-it-from-an-agent'}>Read the agent guide</a>.</>],
  ['Can I send a file without pairing?', <>Yes. Run <code>lantern send ./notes.md</code> on the sender. Share the code privately and run <code>lantern receive &lt;share-code&gt;</code> on the other device.</>],
  ['What if my laptop is unreachable?', <>Check that both devices are online and running Lantern. Run <code>lantern doctor --probe-peers</code> to test connectivity. <a href={repo + '#when-something-is-not-working'}>Troubleshoot a connection</a>.</>]
]

function Questions() {
  return <section className="split questions" id="questions">
    <h2>Common questions</h2>
    <div>{questions.map(([question, answer]) =>
      <details key={question}>
        <summary>{question}<Plus/></summary>
        <p>{answer}</p>
      </details>
    )}</div>
  </section>
}

function App() {
  return <>
    <Header/>
    <main className="wrap">
      <Hero/>
      <Transfer/>
      <Quickstart/>
      <Questions/>
    </main>
    <footer className="wrap">
      <a className="brand" href="#"><img src={logo} alt=""/>Lantern</a>
      <div className="resources">
        <a href={repo + '/releases'}>Releases</a>
        <a href={docs}>Docs</a>
        <a href={repo + '/blob/main/docs/daemon-api.md'}>HTTP API</a>
        <a href={repo + '/security'}>Security</a>
        <a href={repo}>GitHub</a>
      </div>
      <p>Lantern is pre-alpha. The write path hasn’t been independently audited.</p>
    </footer>
  </>
}

createRoot(document.getElementById('root')).render(<App/>)
