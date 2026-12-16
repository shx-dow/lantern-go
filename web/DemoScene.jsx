// Complementary isometric schematic for the demo section: a request leaves the
// console, passes through the local daemon, and reaches the laptop's shared root.
const CX = Math.sqrt(3) / 2
const round = (value) => Math.round(value * 100) / 100
const project = (ox, oy) => (x, y, z = 0) => [
  round(ox + (x - y) * CX),
  round(oy + (x + y) * 0.5 - z)
]
const points = (list) => list.map(([x, y]) => `${x},${y}`).join(' ')
const segments = (list) => list.map(([x, y], i) => `${i ? 'L' : 'M'}${x} ${y}`).join('')

const P = project(250, 200)
const at = (x, y, z) => P(x, y, z)

const Face = ({ p, ...rest }) => <polygon points={points(p)} {...rest}/>

function Box({ x0, x1, y0, y1, z0, z1 }) {
  const top = [at(x0, y0, z1), at(x1, y0, z1), at(x1, y1, z1), at(x0, y1, z1)]
  const left = [at(x0, y1, z1), at(x1, y1, z1), at(x1, y1, z0), at(x0, y1, z0)]
  const right = [at(x1, y0, z1), at(x1, y1, z1), at(x1, y1, z0), at(x1, y0, z0)]
  return <g strokeLinejoin="miter">
    <Face p={left} fill="#0f1417" stroke="#4f5b5f" strokeWidth="1.2"/>
    <Face p={right} fill="#13191c" stroke="#485458" strokeWidth="1.2"/>
    <Face p={top} fill="#1b2226" stroke="#687579" strokeWidth="1.3"/>
    <path d={`M${at(x0, y1, z1)[0]} ${at(x0, y1, z1)[1]}L${at(x1, y1, z1)[0]} ${at(x1, y1, z1)[1]}L${at(x1, y0, z1)[0]} ${at(x1, y0, z1)[1]}`}
      stroke="#e4e6da" strokeOpacity=".5" strokeWidth="1.3"/>
    <path d={segments([at(x1, y1, z0), at(x1, y1, z1)])} stroke="#dce0d4" strokeOpacity=".22" strokeWidth="1"/>
  </g>
}

const plate = [at(-140, -110), at(140, -110), at(140, 110), at(-140, 110)]
const gridLines = [
  ...[-70, 0, 70].map((x) => segments([at(x, -110), at(x, 110)])),
  ...[-55, 0, 55].map((y) => segments([at(-140, y), at(140, y)]))
].join('')
const corner = ([x, y]) => `M${round(x - 3)} ${y}H${round(x + 3)}M${x} ${round(y - 3)}V${round(y + 3)}`
const crosses = [at(-140, -110), at(140, -110), at(140, 110), at(-140, 110)].map(corner).join('')

const consolePort = at(-58, 90, 18)
const daemonIn = at(4, 28, 18)
const daemonOut = at(28, 0, 18)
const sharePort = at(90, -62, 18)
const route = `${segments([consolePort, daemonIn])}${segments([daemonOut, sharePort])}`

// The inset console screen and the file card on the share node.
const consoleInset = [at(-113, 71, 22), at(-67, 71, 22), at(-67, 109, 22), at(-113, 109, 22)]
const daemonCore = [at(-12, -12, 42), at(12, -12, 42), at(12, 12, 42), at(-12, 12, 42)]
const daemonDot = [at(-4, -4, 42), at(4, -4, 42), at(4, 4, 42), at(-4, 4, 42)]
const fileTop = [at(72, -108, 32), at(108, -108, 32), at(108, -72, 32), at(72, -72, 32)]
const fileLeft = [at(72, -72, 32), at(108, -72, 32), at(108, -72, 28), at(72, -72, 28)]
const fileRight = [at(108, -108, 32), at(108, -72, 32), at(108, -72, 28), at(108, -108, 28)]
const fileLine = (y, x0, x1) => segments([at(x0, y, 32), at(x1, y, 32)])

export default function DemoScene({ agent, run }) {
  const leftName = agent ? '01 / AGENT' : '01 / TERMINAL'
  const leftNote = agent ? 'MCP / devices > read' : 'CLI / lantern get'
  return <>
    <svg className={`demo-scene${run ? ' is-played' : ''}`} viewBox="24 64 452 272" fill="none" aria-hidden="true">
      {/* drafting plate */}
      <polygon points={points(plate)} fill="#0c0f11" stroke="#323b3e" strokeWidth="1.2"/>
      <path d={gridLines} stroke="#8fa296" strokeOpacity=".15" strokeWidth=".9"/>
      <path d={crosses} stroke="#71817a" strokeWidth="1.1" strokeOpacity=".85"/>

      {/* request route, pulse and direction mark */}
      <path d={route} stroke="#b4fb66" strokeOpacity=".86" strokeWidth="1.7"/>
      <path d="M334 192L340 196L334 200" stroke="#b4fb66" strokeOpacity=".9" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
      <g className="demo-pulse" key={run}>
        <circle cx={consolePort[0]} cy={consolePort[1]} r="5.4" stroke="#b4fb66" strokeOpacity=".35" strokeWidth="1.1"/>
        <circle cx={consolePort[0]} cy={consolePort[1]} r="3" fill="#b4fb66"/>
      </g>

      {/* 01: console */}
      <Box x0={-122} x1={-58} y0={62} y1={118} z0={0} z1={22}/>
      <Face p={consoleInset} fill="#0b0f11" stroke="#7c8984" strokeWidth="1"/>
      <path d="M85 173L92 179L85 185M97 185H106" stroke="#b4fb66" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round"/>

      {/* 02: local daemon */}
      <Box x0={-28} x1={28} y0={-28} y1={28} z0={0} z1={42}/>
      <Face p={daemonCore} fill="#192811" stroke="#b4fb66" strokeOpacity=".85" strokeWidth="1.2"/>
      <Face p={daemonDot} fill="#b4fb66"/>

      {/* 03: paired laptop shared root */}
      <Box x0={62} x1={118} y0={-118} y1={-62} z0={0} z1={28}/>
      <Face p={fileLeft} className="demo-share-side" strokeWidth="1"/>
      <Face p={fileRight} className="demo-share-side" strokeWidth="1"/>
      <Face p={fileTop} className="demo-share-file" strokeWidth="1.1"/>
      <path d={fileLine(-104, 82, 100)} stroke="#b4fb66" strokeOpacity=".8" strokeWidth="1.3" strokeLinecap="round"/>
      <path d={fileLine(-94, 82, 94)} stroke="#b4fb66" strokeOpacity=".55" strokeWidth="1.3" strokeLinecap="round"/>

      {/* connection ports */}
      <g>
        {[consolePort, daemonIn, daemonOut, sharePort].map(([x, y], i) =>
          <g key={i}>
            <circle cx={x} cy={y} r="3.2" fill="#0b0e10" stroke="#b4fb66" strokeWidth="1.3"/>
            <circle cx={x} cy={y} r="1.1" fill="#b4fb66"/>
          </g>
        )}
      </g>
    </svg>
    <div className="demo-labels">
      <div>
        <span className="demo-label-main">{leftName}</span>
        <span className="demo-label-note">{leftNote}</span>
      </div>
      <div>
        <span className="demo-label-main">02 / LANTERND</span>
        <span className="demo-label-note">127.0.0.1:43782</span>
      </div>
      <div>
        <span className="demo-label-main">03 / LAPTOP</span>
        <span className="demo-label-note">~/Share/notes.md</span>
      </div>
    </div>
  </>
}
