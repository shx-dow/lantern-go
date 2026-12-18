import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { ArrowUpRight, Check, Copy, Download, Plus, BookOpen, Sun, Moon } from 'lucide-react'
import '@fontsource-variable/inter/index.css'
import '@fontsource/ibm-plex-mono/latin-400.css'
import './style.css'
import github from './github.svg'
import Transfer from './Transfer.jsx'
import HeroScene from './HeroScene.jsx'
import { Manual, StepMark } from './GuideArt.jsx'
import { DirectScene, SharedScene, AgentScene } from './WhyScene.jsx'

const repo = 'https://github.com/shx-dow/lantern-go'
const docs = repo + '#readme'

function ThemeToggle() {
  const [light, setLight] = useState(document.documentElement.dataset.theme === 'light')
  const label = light ? 'Switch to dark theme' : 'Switch to light theme'

  function toggle() {
    const theme = light ? 'dark' : 'light'
    document.documentElement.dataset.theme = theme
    document.querySelector('meta[name="theme-color"]').content = light ? '#090a0b' : '#ffffff'
    setLight(!light)
    try {
      localStorage.setItem('lantern-theme', theme)
    } catch { /* The switch still works for this visit. */ }
  }

  return <button className="theme-toggle" onClick={toggle} aria-label={label} title={label}>
    {light ? <Moon/> : <Sun/>}
  </button>
}

function Header() {
  return <header>
    <div className="wrap bar">
      <a className="brand" href="./"><span className="mark" aria-hidden="true"/>Lantern</a>
      <nav aria-label="Primary">
        <a href="#why">Features</a>
        <a href="#features">Demo</a>
        <a href="#how">Quickstart</a>
        <a href="#questions">FAQ</a>
        <a href={docs}>Docs <ArrowUpRight size={13}/></a>
      </nav>
      <div className="header-tools">
        <ThemeToggle/>
        <a className="github" href={repo}><img src={github} alt="" />GitHub</a>
      </div>
    </div>
  </header>
}

function DownloadLink() {
  return <a className="primary" href={repo + '/releases'}><Download size={18}/> Download Lantern</a>
}

function Hero() {
  return <section className="hero">
    <div className="intro">
      <h1>Move files.<br/><span>Skip the cloud.</span></h1>
      <p>Fetch files directly from your paired devices with a terminal command or your AI agent.</p>
      <div className="actions">
        <DownloadLink/>
        <a className="secondary" href="#how"><BookOpen size={18}/> Quickstart</a>
      </div>
    </div>
    <HeroScene/>
  </section>
}

const benefits = [
  {
    title: 'Device to device',
    Art: DirectScene,
    body: 'Transfer files directly between your machines. No account or cloud storage required.'
  },
  {
    title: 'Only what you share',
    Art: SharedScene,
    body: 'You choose the folders. Paired devices can read them, but need permission to write.'
  },
  {
    title: 'Terminal or agent',
    Art: AgentScene,
    body: 'Save a local copy with one command or let your agent read a file in place.'
  }
]

function Why() {
  return <section id="why" className="section why-cards" aria-label="Why Lantern">
    {benefits.map(({ title, Art, body }) =>
      <article className="why-card" key={title}>
        <div className="why-figure"><Art/></div>
        <div>
          <h2>{title}</h2>
          <p>{body}</p>
        </div>
      </article>
    )}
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
    <div className="section-grid">
      <div className="section-intro">
        <h2>Your first transfer</h2>
        <p>Install Lantern on both devices and keep them online.</p>
        <a className="text-link" href={repo + '#install'}>Installation guide <ArrowUpRight/></a>
      </div>
      <div className="guide">
        <div className="stages" role="group" aria-label="Transfer steps">
          {stages.map((label, i) =>
            <button key={label} id={'guide-' + i} aria-current={stage === i ? 'step' : undefined}
              onClick={() => setStage(i)}>
              <StepMark index={i}/>
              <span>{label}</span>
            </button>
          )}
        </div>
        <div key={stage} className="instructions">
          {stage === 0 && <>
            <h3>Laptop</h3>
            <p>In Bash, Zsh or PowerShell, name this device and share a folder in your home directory.</p>
            <Command>lantern setup --device-name laptop --shared-dirs "$HOME/Share"</Command>
            <p>Create a text file at <code>$HOME/Share/notes.md</code> with a short message.</p>
            <h3>Desktop</h3>
            <p>Start Lantern here without sharing a folder.</p>
            <Command>lantern setup</Command>
            <details>
              <summary>Already configured? <Plus/></summary>
              <p>Plain setup reuses your settings. Put <code>notes.md</code> in an existing shared folder. To add a folder, update <code>shared_dirs</code> in <code>lanternd.json</code> and restart the daemon. Use your laptop’s actual device name in the fetch command.</p>
            </details>
          </>}
          {stage === 1 && <>
            <h3>Laptop</h3>
            <p>Generate a single-use invitation and send it privately to your desktop.</p>
            <Command>lantern pair</Command>
            <h3>Desktop</h3>
            <p>Within ten minutes, run this command. Paste just the invitation into the waiting terminal and press Enter.</p>
            <Command>lantern pair -</Command>
            <p>After pairing, the desktop can read files in the laptop’s shared folder.</p>
          </>}
          {stage === 2 && <>
            <h3>Desktop</h3>
            <p>Run this in the folder where you want to save the file.</p>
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
    <div className="section-grid">
      <div className="section-intro">
        <h2>Common questions</h2>
        <Manual/>
      </div>
      <div className="faq-list">
        {questions.map(([question, answer]) =>
          <details key={question}>
            <summary>
              {question}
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
    <span className="mark closing-mark" aria-hidden="true"/>
    <div>
      <h2 id="download-title">Get Lantern</h2>
      <p>Available for macOS, Linux and Windows.</p>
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
          <a className="brand" href="#"><span className="mark" aria-hidden="true"/>Lantern</a>
          <div className="resources">
            <a href={repo + '/releases'}>Releases</a>
            <a href={docs}>Docs</a>
            <a href={repo + '/blob/main/docs/daemon-api.md'}>HTTP API</a>
            <a href={repo + '/security'}>Security</a>
            <a href={repo}>GitHub</a>
          </div>
        </div>
        <div className="footer-bottom">
          <p>Lantern is open source and in pre-alpha. The write path hasn’t been independently audited.</p>
        </div>
      </div>
    </footer>
  </>
}

createRoot(document.getElementById('root')).render(<App/>)
