import { useState } from 'react'
import { ArrowUpRight, Check, Copy, Plus } from 'lucide-react'
import { StepMark } from './GuideArt.jsx'
import { repo } from './links.js'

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

export default function Quickstart() {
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
