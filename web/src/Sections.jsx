import { ArrowUpRight, Download, Plus, BookOpen } from 'lucide-react'
import HeroScene from './HeroScene.jsx'
import { Manual } from './GuideArt.jsx'
import { DirectScene, SharedScene, AgentScene } from './WhyScene.jsx'
import { repo } from './links.js'

function DownloadLink() {
  return <a className="primary" href={repo + '/releases'}><Download size={18}/> Download Lantern</a>
}

export function Hero() {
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

export function Why() {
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

const questions = [
  ['Do both devices need to be online?', <>Yes. Lantern connects directly to the other device when you request a file. Nothing waits in cloud storage for a device to come back online.</>],
  ['What can a paired device access?', <>Pairing is read-only by default: each device can read inside the other’s shared folders. To accept uploads, start the receiver with <code>--allow-writes</code> and <code>--writable-dirs</code>, then grant the sender the <code>read-write</code> tier with <code>lantern trust tier &lt;peer&gt; read-write</code>. An optional <code>lantern trust roots &lt;peer&gt; &lt;dirs...&gt;</code> narrows where that sender may write; it never widens the receiver’s <code>--writable-dirs</code>.</>],
  ['How do I connect my AI agent?', <>Pair your devices, then run <code>lantern connect</code> to see supported clients. For Codex, run <code>lantern connect codex</code>, review the change and restart the client. <a href={repo + '/blob/main/docs/agents.md'}>Read the agent guide</a>.</>],
  ['Where does the text my agent reads go?', <>Lantern sends it to your MCP client. The client may pass it to a hosted model. Check your client’s data settings before sharing sensitive files.</>],
  ['Can I send a file without pairing?', <>Yes. Run <code>lantern send ./notes.md</code> on the sender. Share the code privately and run <code>lantern receive &lt;share-code&gt;</code> on the other device.</>],
  ['What if my laptop is unreachable?', <>Check that both devices are online and running Lantern. Run <code>lantern doctor --probe-peers</code> to test connectivity. <a href={repo + '/blob/main/docs/troubleshooting.md'}>Troubleshoot a connection</a>.</>]
]

export function Questions() {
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

export function Closing() {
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
