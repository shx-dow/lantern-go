import { useState } from 'react'
import { Check, MessageSquare, Terminal } from 'lucide-react'

export default function Transfer() {
  const [agent, setAgent] = useState(true)

  return <section className="section transfer" id="features">
    <div className="section-grid">
      <h2>Check a note on your laptop</h2>
      <div className="example">
        <div className="modes" role="group" aria-label="Example request">
          <button type="button" aria-pressed={agent} onClick={() => setAgent(true)}>
            <MessageSquare/>Agent
          </button>
          <button type="button" aria-pressed={!agent} onClick={() => setAgent(false)}>
            <Terminal/>Terminal
          </button>
        </div>
        <div className="transcript" aria-live="polite" aria-atomic="true">
          {agent ? <>
            <p><span>You</span>Check notes.md on my laptop. When does the demo start?</p>
            <p><span>Agent</span>The demo starts at 3 PM.</p>
          </> : <>
            <code><span aria-hidden="true">$</span>lantern read laptop:notes.md --head 3</code>
            <code><Check size={16} aria-hidden="true"/>Demo starts at 3 PM.</code>
          </>}
        </div>
      </div>
    </div>
  </section>
}
