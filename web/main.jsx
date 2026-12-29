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
        <a href="#features">Demos</a>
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
      <h1>Search files<br/><span>across devices.</span></h1>
      <p>Ask your AI agent to check a log on your workstation, or read it from your terminal. You choose which folders to share.</p>
      <div className="actions">
        <DownloadLink/>
        <a className="secondary" href="#features"><BookOpen size={18}/> See demos</a>
      </div>
    </div>
    <HeroScene/>
  </section>
}

const benefits = [
  {
    title: 'Files on demand',
    Art: DirectScene,
    body: 'Pair your devices once. Read files directly when you need them, without syncing folders or setting up cloud storage.'
  },
  {
    title: 'Only what you share',
    Art: SharedScene,
    body: 'You choose the folders. Paired devices can read them, but need permission to write.'
  },
  {
    title: 'Terminal or AI agent',
    Art: AgentScene,
    body: 'Use the CLI yourself or connect an AI agent through MCP. Both can search file contents and read just the lines you need.'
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

const stages = ['Setup', 'Pair', 'Read']

function Quickstart() {
  const [stage, setStage] = useState(0)
  return <section id="how" className="section setup">
    <div className="section-grid">
      <div className="section-intro">
        <h2>Read your first file</h2>
        <p>Install the same build on both devices. Check that <code>lantern help read</code> works. Start with both online on the same network.</p>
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
            <p>Create an empty folder named <code>Share</code> in your home directory. Save “Demo starts at 3 PM.” in <code>notes.md</code> inside that folder.</p>
            <Command>lantern setup</Command>
            <p>Enter <code>laptop</code> as the name and <code>~/Share</code> at the folder prompt. Check the full path before confirming. Paired readers can read everything in that folder.</p>
            <h3>Desktop</h3>
            <p>Enter <code>desktop</code> as the name, then press Enter at the folder prompt to share nothing. Confirm to start Lantern.</p>
            <Command>lantern setup</Command>
            <details>
              <summary>Already configured? <Plus/></summary>
              <p>Run <code>lantern setup</code> to review shared folders. Put <code>notes.md</code> in one of them or choose <strong>Change shared folders</strong> and follow the restart instructions. Use the name shown by <code>lantern devices</code> in the read command.</p>
            </details>
          </>}
          {stage === 1 && <>
            <h3>Laptop</h3>
            <p>Generate a single-use invitation and send it privately to your desktop.</p>
            <Command>lantern pair</Command>
            <h3>Desktop</h3>
            <p>Run this within ten minutes. At the prompt, paste the full command from the laptop and press Enter. If your build waits silently, paste only the part starting with <code>lantern-pair1.</code> instead.</p>
            <Command>lantern pair -</Command>
            <p>Check that Lantern lists the laptop’s shared folder. New pairings let both devices read each other’s shared folders.</p>
          </>}
          {stage === 2 && <>
            <h3>Desktop</h3>
            <p>Preview the note without saving a copy.</p>
            <Command>lantern read laptop:notes.md --head 3</Command>
            <p>If you see “Demo starts at 3 PM.”, you’re connected.</p>
            <details>
              <summary>Want a local copy? <Plus/></summary>
              <Command>lantern get laptop:notes.md</Command>
              <p>Lantern saves the file in your current folder and won’t overwrite an existing file.</p>
            </details>
            <details>
              <summary>Laptop unreachable? <Plus/></summary>
              <p>Check that both devices are online, then test the connection from the desktop.</p>
              <Command>lantern doctor --probe-peers</Command>
            </details>
          </>}
        </div>
        {stage === stages.length - 1 &&
          <a className="text-link" href={repo + '/blob/main/docs/agents.md'}>Connect your AI agent <ArrowUpRight/></a>}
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
  ['How do I connect my AI agent?', <>Pair your devices, then run <code>lantern connect</code> to see supported clients. For Codex, run <code>lantern connect codex</code>, review the change and restart the client. <a href={repo + '/blob/main/docs/agents.md'}>Read the agent guide</a>.</>],
  ['Where does the text my agent reads go?', <>Lantern sends it to your MCP client. The client may pass it to a hosted model. Check your client’s data settings before sharing sensitive files.</>],
  ['Can I send a file without pairing?', <>Yes. Run <code>lantern send ./notes.md</code> on the sender. Share the code privately and run <code>lantern receive &lt;share-code&gt;</code> on the other device.</>],
  ['What if my laptop is unreachable?', <>Check that both devices are online and running Lantern. Run <code>lantern doctor --probe-peers</code> to test connectivity. <a href={repo + '/blob/main/docs/troubleshooting.md'}>Troubleshoot a connection</a>.</>]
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
      <p>Pre-alpha for macOS, Linux and Windows. Check <code>lantern help all</code> for commands in your build.</p>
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
