import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { ArrowUpRight, Check, Copy, Download, Plus, BookOpen } from 'lucide-react'
import '@fontsource-variable/inter/index.css'
import '@fontsource/ibm-plex-mono/latin-400.css'
import './style.css'
import logo from './lantern.svg'
import github from './github.svg'
import Transfer from './Transfer.jsx'
import HeroScene from './HeroScene.jsx'
import { DirectScene, SharedScene, AgentScene } from './WhyScene.jsx'

const repo = 'https://github.com/shx-dow/lantern-go'
const docs = repo + '#readme'
function Header() {
  return <header>
    <div className="wrap bar">
      <a className="brand" href="./"><img src={logo} alt="" />Lantern</a>
      <nav aria-label="Primary">
        <a href="#why"><span className="nav-num" aria-hidden="true">01</span>Why</a>
        <a href="#features"><span className="nav-num" aria-hidden="true">02</span>Demo</a>
        <a href="#how"><span className="nav-num" aria-hidden="true">03</span>Quickstart</a>
        <a href="#questions"><span className="nav-num" aria-hidden="true">04</span>FAQ</a>
        <a href={docs}>Docs <ArrowUpRight size={13}/></a>
      </nav>
      <a className="github" href={repo}><img src={github} alt="" />GitHub</a>
    </div>
  </header>
}

function DownloadLink() {
  return <a className="primary" href={repo + '/releases'}><Download size={18}/> Download Lantern</a>
}

function Hero() {
  return <section className="hero">
    <div className="intro">
      <div className="eyebrow"><i/> Open source <b>/</b> Pre-alpha</div>
      <h1>Move files.<br/><span>Skip the cloud.</span></h1>
      <p>Fetch files from a paired device with a terminal command or a request to your AI agent. No account or cloud storage needed.</p>
      <div className="actions">
        <DownloadLink/>
        <a className="secondary" href="#how"><BookOpen size={18}/> Quickstart</a>
      </div>
      <div className="platforms">macOS <b>·</b> Linux <b>·</b> Windows</div>
    </div>
    <HeroScene/>
  </section>
}

const benefits = [
  {
    tag: 'Direct / P2P',
    title: 'Device to device',
    Art: DirectScene,
    body: 'Fetch a file from another machine without uploading it to cloud storage or creating an account.'
  },
  {
    tag: 'Read-only by default',
    title: 'Only what you share',
    Art: SharedScene,
    body: 'Choose which folders to share. Paired devices can read those files by default. Writes need separate permission.'
  },
  {
    tag: 'CLI / MCP',
    title: 'Terminal or agent',
    Art: AgentScene,
    body: 'Save a local copy with one command, or ask your AI agent to read a shared file by name.'
  }
]

function Why() {
  return <section id="why" className="section why">
    <div className="section-meta" aria-hidden="true">
      <span className="section-index">01</span>
      <span className="section-name">Why Lantern</span>
      <span className="section-rule"/>
      <span className="section-note">Direct by design</span>
    </div>
    <div className="section-grid why-grid">
      <div className="section-intro why-intro">
        <h2>Why Lantern?</h2>
        <p>Leave your files where they are. Fetch only what you need.</p>
      </div>
      <div className="why-cards">
        {benefits.map(({ tag, title, Art, body }) =>
          <article className="why-card" key={title}>
            <div className="why-figure"><Art/></div>
            <div className="why-copy">
              <span className="why-tag">{tag}</span>
              <h3>{title}</h3>
              <p>{body}</p>
            </div>
          </article>
        )}
      </div>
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
    <code>{children.split(' ').map((word, i) =>
      <span key={i}>{i > 0 && ' '}{word}</span>
    )}</code>
    <button type="button" onClick={copy} onBlur={() => setStatus('')} aria-label={`Copy ${children}`} title="Copy command">
      {status === 'Copied' ? <Check/> : <Copy/>}
    </button>
    <small role="status">{status}</small>
  </div>
}

const stages = ['Setup', 'Pair', 'Fetch']

function Quickstart() {
  const [stage, setStage] = useState(0)
  return <section id="how" className="section setup">
    <div className="section-meta" aria-hidden="true">
      <span className="section-index">03</span>
      <span className="section-name">Quickstart</span>
      <span className="section-rule"/>
      <span className="section-note">First transfer</span>
    </div>
    <div className="section-grid">
      <div className="section-intro">
        <h2>Your first transfer</h2>
        <p>Install Lantern on both machines and keep them online. You’ll share a folder on your laptop and fetch a file from your desktop.</p>
        <a className="text-link" href={repo + '#install'}>Installation guide <ArrowUpRight/></a>
      </div>
      <div className="guide">
        <div className="stages" role="group" aria-label="Transfer steps">
          {stages.map((label, i) =>
            <button key={label} id={'guide-' + i} aria-current={stage === i ? 'step' : undefined}
              onClick={() => setStage(i)}><span>0{i + 1}</span>{label}</button>
          )}
        </div>
        <div key={stage} className="instructions">
          {stage === 0 && <>
            <h3>Set up both devices</h3>
            <h4>Laptop</h4>
            <p>In Bash, Zsh or PowerShell, name this device and share a folder in your home directory.</p>
            <Command>lantern setup --device-name laptop --shared-dirs "$HOME/Share"</Command>
            <p>Create a text file at <code>$HOME/Share/notes.md</code> with a short message.</p>
            <h4>Desktop</h4>
            <p>Start Lantern here without sharing a folder.</p>
            <Command>lantern setup</Command>
            <details>
              <summary>Already configured? <Plus/></summary>
              <p>Plain setup reuses your settings. Put <code>notes.md</code> in an existing shared folder. To add a folder, update <code>shared_dirs</code> in <code>lanternd.json</code> and restart the daemon. Use your laptop’s actual device name in the fetch command.</p>
            </details>
          </>}
          {stage === 1 && <>
            <h3>Pair your devices</h3>
            <h4>Laptop</h4>
            <p>Switch back to the laptop. Generate a single-use invitation and send it privately to your desktop.</p>
            <Command>lantern pair</Command>
            <h4>Desktop</h4>
            <p>Within ten minutes, run this command. Paste just the invitation into the waiting terminal and press Enter.</p>
            <Command>lantern pair -</Command>
            <p>After pairing, the desktop can read files in the laptop’s shared folder.</p>
          </>}
          {stage === 2 && <>
            <h3>Fetch notes.md</h3>
            <h4>Desktop</h4>
            <p>Stay on the desktop. Open a terminal in the folder where you want the file and run this command.</p>
            <Command>lantern get laptop:notes.md</Command>
            <p>Open <code>notes.md</code> in the current folder to check your message. Lantern won’t overwrite an existing file.</p>
            <details>
              <summary>Laptop unreachable? <Plus/></summary>
              <p>Check that both devices are online, then test the connection from the desktop.</p>
              <Command>lantern doctor --probe-peers</Command>
            </details>
          </>}
        </div>
        {stage < stages.length - 1 &&
          <button className="advance" onClick={() => {
            setStage(stage + 1)
            document.getElementById('guide-' + (stage + 1)).focus()
          }}>Next · {stages[stage + 1]} →</button>}
      </div>
    </div>
  </section>
}

const questions = [
  ['Do both devices need to be online?', <>Yes. Lantern connects directly to the other device when you request a file. Nothing waits in cloud storage for a device to come back online.</>],
  ['What can a paired device access?', <>Pairing is read-only by default: each device can read inside the other’s shared folders. To accept uploads, start the receiver with <code>--allow-writes</code> and <code>--writable-dirs</code>, then grant the sender the <code>read-write</code> tier with <code>lantern trust tier &lt;peer&gt; read-write</code>. An optional <code>lantern trust roots &lt;peer&gt; &lt;dirs...&gt;</code> narrows where that sender may write; it never widens the receiver’s <code>--writable-dirs</code>.</>],
  ['How do I connect my AI agent?', <>With the daemon running and devices paired, run <code>lantern mcp --print-config</code>. Paste the result into your MCP client’s server configuration and restart the client. <a href={repo + '#use-it-from-an-agent'}>Read the agent guide</a>.</>],
  ['Can I send a file without pairing?', <>Yes. Run <code>lantern send ./notes.md</code> on the sender. Share the code privately and run <code>lantern receive &lt;share-code&gt;</code> on the other device.</>],
  ['What if my laptop is unreachable?', <>Check that both devices are online and running Lantern. Run <code>lantern doctor --probe-peers</code> to test connectivity. <a href={repo + '#when-something-is-not-working'}>Troubleshoot a connection</a>.</>]
]

function Questions() {
  return <section className="section questions" id="questions">
    <div className="section-meta" aria-hidden="true">
      <span className="section-index">04</span>
      <span className="section-name">FAQ</span>
      <span className="section-rule"/>
      <span className="section-note">Access &amp; setup</span>
    </div>
    <div className="section-grid">
      <div className="section-intro">
        <h2>Common questions</h2>
        <p>Short answers about access, writes and agents.</p>
      </div>
      <div className="faq-list">
        {questions.map(([question, answer], i) =>
          <details key={question}>
            <summary>
              <span className="faq-q"><span className="faq-num" aria-hidden="true">{String(i + 1).padStart(2, '0')}</span>{question}</span>
              <Plus/>
            </summary>
            <p>{answer}</p>
          </details>
        )}
      </div>
    </div>
  </section>
}

function Closing() {
  return <section className="closing" id="download" aria-labelledby="download-title">
    <svg className="closing-mark" viewBox="0 0 360 240" fill="none" aria-hidden="true">
      <g stroke="#35413e">
        <path d="M20 140 180 55 340 140 180 225Z M20 140H340 M180 55V225" strokeDasharray="3 5"/>
        <path d="M14 140h12m-6-6v12m314-6h12m-6-6v12M174 225h12m-6-6v12"/>
      </g>
      <path d="M88 74v66m92-17v66m92-115v66" stroke="#829778" strokeDasharray="3 5"/>
      <path d="M88 140 180 189 272 140V158L180 207 88 158Z" fill="#1b2a16" stroke="#b4fb66"/>
      <path d="M180 189v18" stroke="#b4fb66"/>
      <g className="closing-layer">
        <path d="M88 74 180 25 272 74 180 123Z" fill="#b4fb66"/>
        <path d="M88 74 180 123 272 74V85L180 134 88 85Z" fill="#486637" stroke="#b4fb66"/>
      </g>
    </svg>
    <div>
      <div className="eyebrow"><i/> Pre-alpha · macOS / Linux / Windows</div>
      <h2 id="download-title">Pair your devices.</h2>
      <p>Install Lantern on both machines to make your first transfer.</p>
      <div className="actions">
        <DownloadLink/>
        <a className="text-link" href={repo + '#install'}>Installation guide <ArrowUpRight/></a>
      </div>
    </div>
  </section>
}

function App() {
  return <>
    <Header/>
    <main className="wrap">
      <Hero/>
      <Why/>
      <Transfer/>
      <Quickstart/>
      <Questions/>
      <Closing/>
    </main>
    <footer>
      <div className="wrap">
        <div className="footer-top">
          <a className="brand" href="#"><img src={logo} alt=""/>Lantern</a>
          <div className="resources">
            <a href={repo + '/releases'}>Releases</a>
            <a href={docs}>Docs</a>
            <a href={repo + '/blob/main/docs/daemon-api.md'}>HTTP API</a>
            <a href={repo + '/security'}>Security</a>
            <a href={repo}>GitHub</a>
          </div>
        </div>
        <div className="footer-bottom">
          <p>Lantern is pre-alpha. The write path hasn’t been independently audited.</p>
          <span className="footer-tag" aria-hidden="true">P2P / CLI / MCP</span>
        </div>
      </div>
    </footer>
  </>
}

createRoot(document.getElementById('root')).render(<App/>)
