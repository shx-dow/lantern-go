import { useState } from 'react'
import { Terminal, MessageSquare, Play, RotateCcw } from 'lucide-react'
import DemoScene from './DemoScene.jsx'

export default function Transfer() {
  const [agent, setAgent] = useState(true)
  const [run, setRun] = useState(0)
  function changeMode(value) {
    setAgent(value)
    setRun(0)
  }
  return <section className="section transfer" id="features">
    <div className="section-meta" aria-hidden="true">
      <span className="section-index">02</span>
      <span className="section-name">Demo</span>
      <span className="section-rule"/>
      <span className="section-note">Request path</span>
    </div>
    <div className="section-grid">
      <div className="request">
        <h2>Ask for a file by name.</h2>
        <p className="request-copy">Once you pair your devices, your agent can read a file from a shared folder. You can also save a local copy from the terminal.</p>
        <div className="modes" role="group" aria-label="Example request">
          <button type="button" aria-pressed={agent} onClick={() => changeMode(true)}><MessageSquare/><span>Agent</span></button>
          <button type="button" aria-pressed={!agent} onClick={() => changeMode(false)}><Terminal/><span>Terminal</span></button>
        </div>
        <div className="example">
          <span className="example-prefix" aria-hidden="true">{agent ? '>' : '$'}</span>
          {agent ? <span className="request-text">Read notes.md from laptop.</span> : <code>lantern get laptop:notes.md</code>}
          <button type="button" onClick={() => setRun(run + 1)} aria-label={run ? 'Replay example' : 'Play example'} title={run ? 'Replay example' : 'Play example'}>
            {run ? <RotateCcw/> : <Play fill="currentColor"/>}
          </button>
        </div>
        <p className={`result${run ? ' is-active' : ''}`} role="status">
          {run ? (agent ? 'The agent reads notes.md from your laptop.' : 'The desktop saves a copy of notes.md.') : 'Play the example to follow the request.'}
        </p>
      </div>
      <div className="diagram">
        <DemoScene agent={agent} run={run}/>
      </div>
    </div>
  </section>
}
