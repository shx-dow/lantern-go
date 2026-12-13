import { useState } from 'react'
import { Terminal, MessageSquare, Play, RotateCcw } from 'lucide-react'

// A single mountain range continues across the two displays.
function Displays() {
  return <svg className="displays" viewBox="0 0 700 385" aria-hidden="true">
    <defs>
      <linearGradient id="sky" x2="0" y2="1">
        <stop stopColor="#121e47"/><stop offset=".6" stopColor="#5688c6"/>
        <stop offset="1" stopColor="#bbf5de"/>
      </linearGradient>
      <linearGradient id="chassis" x2="0" y2="1">
        <stop stopColor="#8d99ab"/><stop offset=".08" stopColor="#465061"/>
        <stop offset=".7" stopColor="#202631"/><stop offset="1" stopColor="#0d1016"/>
      </linearGradient>
      <linearGradient id="edge">
        <stop stopColor="#4a505e"/><stop offset=".08" stopColor="#939eaa"/>
        <stop offset=".5" stopColor="#495564"/><stop offset=".92" stopColor="#848f9d"/>
        <stop offset="1" stopColor="#29313e"/>
      </linearGradient>
      <radialGradient id="haze">
        <stop stopColor="#4779b6" stopOpacity=".26"/><stop offset="1" stopColor="#4779b6" stopOpacity="0"/>
      </radialGradient>
      <pattern id="stars" width="91" height="49" patternUnits="userSpaceOnUse" fill="#c1ddff">
        <circle cx="12" cy="6" r=".8"/><circle cx="48" cy="32" r="1"/>
        <circle cx="80" cy="10" r=".6"/><circle cx="20" cy="41" r=".5"/>
      </pattern>
      <g id="pine" fill="#0c1626">
        <path d="M0 0l-4 12h2l-5 10h3l-6 12h20L4 22h3L2 12h2Z"/>
      </g>
      <g id="range">
        <rect width="440" height="128" fill="url(#sky)"/>
        <rect width="440" height="90" fill="url(#stars)"/>
        <circle cx="314" cy="42" r="17" fill="#e1ffec"/>
        <path d="M0 60l31 17 36-39 31 25 13-9 33 29 33-19 40 23 50-22 30 11 38-17 17 8 36-30 52 34v57H0" fill="#41639a"/>
        <path d="M42 65l25-27 23 19-22-10-7 8 2-8zm320-6 26-22 30 20-29-11-5 5 1-6z" fill="#b1daee"/>
        <path d="M0 46l29 21 24-6 67 36 32-12 60 20 52-8 43-14 13 4 47-24 19 9 54-20v76H0" fill="#223e69"/>
        <path d="M0 72l84 27 51 9 62-9 71 11 69-5 103-32v55H0" fill="#152947"/>
        <path d="M0 85l53 17 72 16 78-9 80 12 58-7 99-19v33H0" fill="#0c1626"/>
        {Array.from({ length: 70 }, (_, i) => {
          const x = i * 6.4
          const y = 100 + 25 * Math.sin(i / 22)
          const scale = .23 + (i * 17 % 11) / 15
          return <use key={i} href="#pine" transform={`translate(${x} ${y - 30 * scale}) scale(${scale})`}/>
        })}
      </g>
      <clipPath id="screen"><rect width="220" height="128" rx="4"/></clipPath>
    </defs>
    <ellipse cx="350" cy="180" rx="355" ry="180" fill="url(#haze)"/>
    <path d="M11 292H689" stroke="#414752"/>
    <rect x="37" y="137" width="236" height="152" rx="10" fill="#10131a" stroke="url(#chassis)" strokeWidth="3"/>
    <g transform="translate(45 145)" clipPath="url(#screen)"><use href="#range"/></g>
    <path d="M16 281h278q0 11-15 11H31q-15 0-15-11" fill="url(#edge)"/>
    <path d="M129 281h52l-5 4h-42" fill="#303846"/>
    <path d="M529 218h44l4 64 33 6v4H492v-4l33-6Z" fill="url(#chassis)"/>
    <rect x="422" y="86" width="258" height="166" rx="10" fill="#10131a" stroke="url(#chassis)" strokeWidth="3"/>
    <g transform="translate(430 94) scale(1.1)" clipPath="url(#screen)"><use href="#range" x="-220"/></g>
    <circle cx="656" cy="244" r="2" fill="#b4fb66"/>
    <path d="M155 206H551" stroke="#0b111c" strokeOpacity=".48" strokeWidth="5"/>
    <path d="M155 206H551" stroke="#b4fb66" strokeWidth="2" strokeDasharray="4 6"/>
    {[155,551].map(x => <g key={x}><circle cx={x} cy="206" r="10" fill="#132132"/>
      <circle cx={x} cy="206" r="5" fill="#b4fb66"/></g>)}
    <g textAnchor="middle" fill="#c9d4e2" fontSize="17" fontFamily="IBM Plex Mono, monospace">
      <text x="155" y="331">laptop</text><text x="551" y="331">desktop</text>
    </g>
  </svg>
}

export default function Transfer() {
  const [agent, setAgent] = useState(true)
  const [run, setRun] = useState(0)
  function changeMode(value) {
    setAgent(value)
    setRun(0)
  }
  return <section className="transfer split" id="features">
    <div className="request">
      <h2>Ask for a file by name.</h2>
      <p>Once you pair your devices, your agent can read a file from a shared folder. You can also save a local copy from the terminal.</p>
      <div className="modes" role="group" aria-label="Example request">
        <button aria-pressed={agent} onClick={() => changeMode(true)}><MessageSquare/>Agent</button>
        <button aria-pressed={!agent} onClick={() => changeMode(false)}><Terminal/>Terminal</button>
      </div>
      <div className="example">
        {agent ? 'Read notes.md from laptop.' : <code>lantern get laptop:notes.md</code>}
        <button onClick={() => setRun(run + 1)} aria-label={run ? 'Replay example' : 'Play example'} title={run ? 'Replay example' : 'Play example'}>
          {run ? <RotateCcw/> : <Play fill="currentColor"/>}
        </button>
      </div>
      <div className="result" role="status" key={run}>
        {run ? (agent ? 'The agent reads notes.md from your laptop.' : 'The desktop saves a copy of notes.md.') : 'Play the example to see the transfer.'}
      </div>
    </div>
    <div className="diagram" aria-hidden="true">
      <Displays/>
      <div className={run ? 'file moving' : 'file'} key={run}>
        <svg viewBox="0 0 42 50" fill="none">
          <path d="M5 1H27L41 15V45Q41 49 37 49H5Q1 49 1 45V5Q1 1 5 1" fill="#b4fb66"/>
          <path d="M27 1V15H41" fill="#598d27"/>
          <path d="M10 24H31M10 30H31M10 36H24" stroke="#27400e" strokeWidth="2.5"/>
        </svg>
        <code>notes.md</code>
      </div>
    </div>
  </section>
}
