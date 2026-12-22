// Minimal isometric schematics for "Why Lantern?". Same 30° projection and
// graphite/lime palette as the hero and demo scenes.
const CX = Math.sqrt(3) / 2
const round = (value) => Math.round(value * 100) / 100
const project = (ox, oy) => (x, y, z = 0) => [
  round(ox + (x - y) * CX),
  round(oy + (x + y) * 0.5 - z)
]
const points = (list) => list.map(([x, y]) => `${x},${y}`).join(' ')
const segments = (list) => list.map(([x, y], i) => `${i ? 'L' : 'M'}${x} ${y}`).join('')
const corner = ([x, y]) => `M${round(x - 3)} ${y}H${round(x + 3)}M${x} ${round(y - 3)}V${round(y + 3)}`

const Face = ({ p, ...rest }) => <polygon points={points(p)} {...rest}/>

function Plate({ at }) {
  const corners = [at(-68, -58), at(68, -58), at(68, 58), at(-68, 58)]
  return <Face p={corners} fill="var(--art-paper, #0c0f11)" stroke="var(--art-grid, #20282a)"/>

}

function Box({ at, x0, x1, y0, y1, z0, z1, top = 'var(--art-grid, #1b2226)', left = 'var(--art-surface, #0f1417)', right = 'var(--art-side, #13191c)' }) {
  const topFace = [at(x0, y0, z1), at(x1, y0, z1), at(x1, y1, z1), at(x0, y1, z1)]
  const leftFace = [at(x0, y1, z1), at(x1, y1, z1), at(x1, y1, z0), at(x0, y1, z0)]
  const rightFace = [at(x1, y0, z1), at(x1, y1, z1), at(x1, y1, z0), at(x1, y0, z0)]
  return <g strokeLinejoin="miter">
    <Face p={leftFace} fill={left} stroke="var(--art-edge, #4f5b5f)" strokeWidth="1.2"/>
    <Face p={rightFace} fill={right} stroke="var(--art-edge, #485458)" strokeWidth="1.2"/>
    <Face p={topFace} fill={top} stroke="var(--art-detail, #687579)" strokeWidth="1.3"/>
    <path d={segments([at(x0, y1, z1), at(x1, y1, z1), at(x1, y0, z1)])}
      stroke="var(--art-ink, #e4e6da)" strokeOpacity=".5" strokeWidth="1.3"/>
  </g>
}

export function DirectScene() {
  const at = project(120, 70)
  const lid = [at(-50, 20, 5), at(-26, 20, 5), at(-26, 20, 29), at(-50, 20, 29)]
  const lidInset = [at(-46, 20, 9), at(-30, 20, 9), at(-30, 20, 25), at(-46, 20, 25)]
  const screen = [at(24, -20, 23), at(38, -20, 23), at(38, -20, 9), at(24, -20, 9)]
  const from = at(-27, 20, 25)
  const to = at(24, -20, 22)
  const mid = [round((from[0] + to[0]) / 2), round((from[1] + to[1]) / 2)]
  return <svg className="why-art" viewBox="0 0 240 140" fill="none" aria-hidden="true" focusable="false">
    <Plate at={at}/>
    {/* laptop */}
    <Box at={at} x0={-50} x1={-26} y0={20} y1={40} z0={0} z1={5}/>
    <Face p={lid} fill="var(--art-grid, #1b2125)" stroke="var(--art-detail, #687579)" strokeWidth="1.3"/>
    <Face p={lidInset} fill="var(--art-paper, #080b0d)" stroke="var(--art-detail, #87918c)" strokeWidth="1"/>
    <path d={segments([at(-42, 20, 21), at(-34, 20, 21)])} stroke="var(--accent)" strokeWidth="1.4" strokeLinecap="round"/>
    <path d={segments([at(-42, 20, 17), at(-37, 20, 17)])} stroke="var(--accent)" strokeOpacity=".55" strokeWidth="1.4" strokeLinecap="round"/>
    {/* desktop */}
    <Box at={at} x0={20} x1={42} y0={-40} y1={-20} z0={0} z1={28}/>
    <Face p={screen} fill="var(--art-paper, #080b0d)" stroke="var(--art-detail, #87918c)" strokeWidth="1"/>
    <path d={segments([at(28, -20, 16), at(31, -20, 13), at(36, -20, 19)])} stroke="var(--accent)" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
    {/* direct route with a file card */}
    <path d={segments([from, to])} stroke="var(--accent)" strokeOpacity=".9" strokeWidth="1.6"/>
    {[from, to].map(([x, y], i) =>
      <g key={i}>
        <circle cx={x} cy={y} r="3.2" fill="var(--art-paper, #090a0c)" stroke="var(--accent)" strokeWidth="1.3"/>
        <circle cx={x} cy={y} r="1.1" fill="var(--accent)"/>
      </g>
    )}
    <g transform={`translate(${mid[0] - 4} ${mid[1] + 2})`}>
      <rect x="-20" y="-11" width="40" height="22" fill="var(--art-paper, #0b0e10)" stroke="var(--accent)" strokeWidth="1.4"/>
      <path d="M-12 -4H-9L-7 -2V5H-12ZM-9 -4V-2H-7" stroke="var(--accent)" strokeWidth="1.1"/>
      <path d="M-3 -2H12M-3 2H9" stroke="var(--accent)" strokeOpacity=".7" strokeWidth="1.2"/>
    </g>
  </svg>
}

function Extrusion({ at, shape, z0, z1, top = 'var(--art-grid, #1b2226)', side = 'var(--art-surface, #101518)' }) {
  let area = 0
  shape.forEach(([x, y], i) => {
    const [nx, ny] = shape[(i + 1) % shape.length]
    area += x * ny - nx * y
  })
  const ccw = area > 0
  const sides = shape.map(([x, y], i) => {
    const [nx, ny] = shape[(i + 1) % shape.length]
    const dx = nx - x
    const dy = ny - y
    const ox = ccw ? dy : -dy
    const oy = ccw ? -dx : dx
    if (ox + oy <= 0) return null
    return <Face key={i} p={[at(x, y, z1), at(nx, ny, z1), at(nx, ny, z0), at(x, y, z0)]}
      fill={side} stroke="var(--art-edge, #4f5b5f)" strokeWidth="1.2"/>
  })
  const topFace = shape.map(([x, y]) => at(x, y, z1))
  return <>
    <g strokeLinejoin="miter">{sides}</g>
    <Face p={topFace} fill={top} stroke="var(--art-detail, #687579)" strokeWidth="1.3"/>
    <path d={segments(topFace.slice(1, 4))} stroke="var(--art-ink, #e4e6da)" strokeOpacity=".45" strokeWidth="1.2"/>
  </>
}

export function SharedScene() {
  const at = project(122, 72)
  const folder = [
    [-42, -6], [-42, -28], [-14, -28], [-6, -38], [14, -38], [22, -28], [40, -28], [40, 24], [-42, 24]
  ]
  const boundary = [at(-54, -46), at(52, -46), at(52, 34), at(-54, 34)]
  const lockLeft = [at(16, 8, 28), at(36, 8, 28), at(36, 8, 14), at(16, 8, 14)]
  const lockRight = [at(36, -12, 28), at(36, 8, 28), at(36, 8, 14), at(36, -12, 14)]
  const lockTop = [at(16, -12, 28), at(36, -12, 28), at(36, 8, 28), at(16, 8, 28)]
  const keyhole = at(26, 8, 21)
  const archA = at(20, -6, 28)
  const archB = at(32, -6, 28)
  return <svg className="why-art" viewBox="0 0 240 140" fill="none" aria-hidden="true" focusable="false">
    <Plate at={at}/>
    <polygon points={points(boundary)} stroke="var(--accent)" strokeOpacity=".55" strokeWidth="1.2" strokeDasharray="4 4"/>
    {boundary.map(corner).map((d, i) => <path key={i} d={d} stroke="var(--accent)" strokeWidth="1.2" strokeOpacity=".85"/>)}
    <Extrusion at={at} shape={folder} z0={0} z1={14}/>
    {/* folder tab lines */}
    <path d={segments([at(-32, 6, 14), at(-32, -6, 14)])} stroke="var(--accent)" strokeOpacity=".7" strokeWidth="1.3" strokeLinecap="round"/>
    <path d={segments([at(-24, 6, 14), at(-4, 6, 14)])} stroke="var(--accent)" strokeOpacity=".4" strokeWidth="1.3" strokeLinecap="round"/>
    {/* padlock */}
    <g strokeLinejoin="miter">
      <Face p={lockLeft} fill="var(--art-surface, #14220f)" stroke="var(--accent)" strokeOpacity=".85" strokeWidth="1.2"/>
      <Face p={lockRight} fill="var(--art-base, #101a0c)" stroke="var(--accent)" strokeOpacity=".65" strokeWidth="1.2"/>
      <Face p={lockTop} fill="var(--art-side, #1d2f13)" stroke="var(--accent)" strokeWidth="1.3"/>
    </g>
    <path d={`M${archA[0]} ${archA[1]} C${archA[0]} ${archA[1] - 12} ${archB[0]} ${archB[1] - 12} ${archB[0]} ${archB[1]} L${archB[0]} ${archB[1] + 3}`}
      stroke="var(--accent)" strokeWidth="2" strokeLinecap="round"/>
    <circle cx={keyhole[0]} cy={keyhole[1]} r="2.2" fill="var(--accent)"/>
    <path d={segments([keyhole, [round(keyhole[0]), round(keyhole[1] + 4)]])} stroke="var(--accent)" strokeWidth="1.3" strokeLinecap="round"/>
  </svg>
}

export function AgentScene() {
  const at = project(120, 68)
  const tPort = at(-14, 28, 16)
  const fLeft = at(-12, -12, 16)
  const aPort = at(14, -28, 16)
  const fRight = at(-12, -24, 16)
  const card = [at(-32, -32, 18), at(-18, -32, 18), at(-18, -18, 18), at(-32, -18, 18)]
  const bubble = [at(18, -16, 13), at(34, -16, 13), at(34, -16, 7), at(18, -16, 7)]
  return <svg className="why-art" viewBox="0 0 240 140" fill="none" aria-hidden="true" focusable="false">
    <Plate at={at}/>
    {/* routes */}
    <path d={segments([tPort, fLeft])} stroke="var(--accent)" strokeOpacity=".88" strokeWidth="1.6"/>
    <path d={segments([aPort, fRight])} stroke="var(--accent)" strokeOpacity=".88" strokeWidth="1.6" strokeDasharray="3 3"/>
    {/* shared file */}
    <Box at={at} x0={-36} x1={-12} y0={-36} y1={-12} z0={0} z1={18}/>
    <Face p={card} fill="var(--art-side, #182611)" stroke="var(--accent)" strokeOpacity=".85" strokeWidth="1.2"/>
    <path d={segments([at(-27, -27, 18), at(-21, -27, 18)])} stroke="var(--accent)" strokeWidth="1.3" strokeLinecap="round"/>
    <path d={segments([at(-28, -24, 18), at(-22, -24, 18)])} stroke="var(--accent)" strokeOpacity=".55" strokeWidth="1.3" strokeLinecap="round"/>
    {/* terminal */}
    <Box at={at} x0={-38} x1={-14} y0={16} y1={40} z0={0} z1={16}/>
    <path d={segments([at(-32, 40, 13), at(-26, 40, 10), at(-32, 40, 7)])} stroke="var(--accent)" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"/>
    <path d={segments([at(-24, 40, 7), at(-19, 40, 7)])} stroke="var(--accent)" strokeWidth="1.6" strokeLinecap="round"/>
    {/* agent */}
    <Box at={at} x0={14} x1={38} y0={-40} y1={-16} z0={0} z1={16}/>
    <polygon points={points(bubble)} stroke="var(--accent)" strokeWidth="1.2" fill="var(--art-surface, #14220f)"/>
    <path d={segments([at(21, -16, 7), at(19, -16, 3), at(25, -16, 7)])} stroke="var(--accent)" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round"/>
    {[22, 26, 30].map((x) => {
      const [cx, cy] = at(x, -16, 10)
      return <circle key={x} cx={cx} cy={cy} r="1.15" fill="var(--accent)"/>
    })}
    {/* ports */}
    {[tPort, fLeft, aPort, fRight].map(([x, y], i) =>
      <g key={i}>
        <circle cx={x} cy={y} r="3" fill="var(--art-paper, #090a0c)" stroke="var(--accent)" strokeWidth="1.3"/>
        <circle cx={x} cy={y} r="1" fill="var(--accent)"/>
      </g>
    )}
  </svg>
}
