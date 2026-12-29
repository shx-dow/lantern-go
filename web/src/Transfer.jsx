import { useState } from 'react'
import { Check, Copy, FileDown, FileSearch, Logs, MessageSquare, Terminal } from 'lucide-react'
import demos from '../demos.json'

const icons = [FileSearch, Logs, FileDown]

function CopyExample({ text, label }) {
  const [status, setStatus] = useState('')
  async function copy() {
    try {
      await navigator.clipboard.writeText(text)
      setStatus('Copied')
    } catch {
      setStatus('Select the text to copy it manually.')
    }
  }
  return <div className="demo-copy">
    <button type="button" onClick={copy} onBlur={() => setStatus('')}>
      {status === 'Copied' ? <Check/> : <Copy/>}{label}
    </button>
    <span role="status">{status}</span>
  </div>
}

export default function Transfer() {
  const [selected, setSelected] = useState(0)
  const [agent, setAgent] = useState(true)
  const demo = demos[selected]

  return <section className="section transfer" id="features" aria-labelledby="demo-title">
    <div className="section-grid">
      <div>
        <h2 id="demo-title">See Lantern in action</h2>
        <div className="demo-choices" role="group" aria-label="Example task">
          {demos.map(({ title }, index) => {
            const Icon = icons[index]
            return <button key={title} type="button" aria-pressed={index === selected}
              onClick={() => setSelected(index)}>
              <Icon aria-hidden="true"/>{title}
            </button>
          })}
        </div>
      </div>
      <div className="example">
        <div className="modes" role="group" aria-label="Show example as">
          <button type="button" aria-pressed={agent} onClick={() => setAgent(true)}>
            <MessageSquare aria-hidden="true"/>Agent
          </button>
          <button type="button" aria-pressed={!agent} onClick={() => setAgent(false)}>
            <Terminal aria-hidden="true"/>Terminal
          </button>
        </div>
        <div aria-live="polite" aria-atomic="true">
          <div className="transcript" key={demo.title}>
            {agent ? <>
              <p><span>You</span>{demo.prompt}</p>
              <p><span>Agent</span>{demo.reply}</p>
              <CopyExample text={demo.prompt} label="Copy prompt"/>
            </> : demo.steps.map(({ command, output }) =>
              <div className="demo-step" key={command}>
                <code><span aria-hidden="true">$</span>{command}</code>
                <code><Check aria-hidden="true"/>{output}</code>
                <CopyExample text={command} label="Copy command"/>
              </div>
            )}
          </div>
        </div>
        <p className="demo-note">Sample results. Use your paired device names and shared paths. <a href="#how">Pair two devices</a></p>
      </div>
    </div>
  </section>
}
