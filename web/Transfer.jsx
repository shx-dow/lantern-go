import { useState } from 'react'
import { Check, MessageSquare, Terminal } from 'lucide-react'

export default function Transfer() {
  const [agent, setAgent] = useState(true)

  return <section className="section transfer" id="features">
    <div className="section-grid">
      <h2>Ask for a file by name</h2>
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
            <p><span>You</span>Check agenda.md on my laptop. When does the demo start?</p>
            <p><span>Agent</span>The demo starts at 3 PM.</p>
          </> : <>
            <code><span aria-hidden="true">$</span>lantern get laptop:agenda.md</code>
            <code><Check size={16} aria-hidden="true"/>wrote agenda.md (24 bytes) from laptop</code>
          </>}
        </div>
      </div>
    </div>
  </section>
}
