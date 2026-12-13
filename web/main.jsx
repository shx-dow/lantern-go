import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { ArrowUpRight, ArrowRight, Download, Terminal, ShieldCheck, Network, Laptop, Monitor, BookOpen } from 'lucide-react'
import '@fontsource-variable/inter/index.css'
import '@fontsource/ibm-plex-mono/latin-400.css'
import './style.css'
import logo from './lantern.svg'
import github from './github.svg'
import stack from './stack.svg'

const repo = 'https://github.com/shx-dow/lantern-go'
const docs = repo + '#readme'
const features = [
  [Network, 'Peer-to-peer', 'Files travel directly between devices over libp2p. No cloud storage or account required.'],
  [Terminal, 'Agent-ready', 'Use the CLI, connect your AI agent via MCP, or build with the local HTTP API.'],
  [ShieldCheck, 'Scoped access', 'Choose which folders to share. Paired devices get read access by default.']
]
const steps = [
  ['Set up both devices', 'Run setup on both machines. On your laptop, share the folder containing notes.md.', 'lantern setup'],
  ['Pair once', 'Run the first command on your laptop. Use the invitation on your desktop within ten minutes while both devices are online.', '# Laptop\nlantern pair\n\n# Desktop\nlantern pair <invitation>'],
  ['Fetch a file', 'On your desktop, use the paired device name to fetch notes.md into the current directory. Here the device is named laptop.', 'lantern get laptop:notes.md']
]

function Header() {
  return <header>
    <div className="wrap bar">
      <a className="brand" href="./"><img src={logo} alt="" />Lantern</a>
      <nav>
        <a href="#features">Features</a>
        <a href="#how">How it works</a>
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
      <img src={stack} alt="" />
      <div className="device laptop"><Laptop size={17}/> laptop <i/></div>
      <div className="device desktop"><Monitor size={16}/> desktop <i/></div>
    </div>
  </section>
}

function Quickstart() {
  const [step, select] = useState(0)
  const [, description, command] = steps[step]
  return <section id="how">
    <div className="eyebrow">Quickstart</div>
    <h2>How it works</h2>
    <div className="demo">
      <div className="steps">
        {steps.map(([title], i) =>
          <button key={title} aria-pressed={step === i} onClick={() => select(i)}>
            <code>0{i+1}</code>{title}<ArrowRight size={18}/>
          </button>
        )}
      </div>
      <div className="terminal" aria-live="polite">
        <p>{description}</p>
        <pre>{command}</pre>
      </div>
    </div>
    <a className="guide" href={repo + '#use-it-from-an-agent'}>Connect your agent via MCP <ArrowUpRight size={16}/></a>
  </section>
}

function App() {
  return <>
    <Header/>
    <main className="wrap">
      <Hero/>
      <section id="features" aria-label="Features">
        {features.map(([Icon,title,body]) => <article key={title}>
          <Icon size={26} strokeWidth={1.65}/>
          <h3>{title}</h3><p>{body}</p>
        </article>)}
      </section>
      <Quickstart/>
    </main>
    <footer className="wrap">Lantern is pre-alpha. The write path hasn’t been independently audited. <a href={repo + '/security'}>Security ↗</a></footer>
  </>
}

createRoot(document.getElementById('root')).render(<App/>)
