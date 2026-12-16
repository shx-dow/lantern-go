import { Check } from 'lucide-react'

// Shared 30° isometric projection: x runs down-right, y runs down-left, z rises.
const CX = Math.sqrt(3) / 2
const round = (value) => Math.round(value * 100) / 100
const project = (ox, oy) => (x, y, z = 0) => [
  round(ox + (x - y) * CX),
  round(oy + (x + y) * 0.5 - z)
]
const points = (list) => list.map(([x, y]) => `${x},${y}`).join(' ')
const segments = (list) => list.map(([x, y], i) => `${i ? 'L' : 'M'}${x} ${y}`).join('')

const mono = 'IBM Plex Mono, monospace'
const laptop = project(145, 248)
const desktop = project(530, 372)
const grid = project(302, 224)

const Face = ({ p, ...rest }) => <polygon points={points(p)} {...rest}/>

// A bounded drafting plate with a sparse 66-unit construction grid.
const gridX = [-39, 27, 93, 159]
const gridY = [50, 116, 182]
const plate = [
  grid(-105, -16), grid(225, -16), grid(225, 215), grid(-105, 215)
]
const gridLines = [
  ...gridX.map((x) => segments([grid(x, -16), grid(x, 215)])),
  ...gridY.map((y) => segments([grid(-105, y), grid(225, y)]))
].join('')
const corner = ([x, y]) => `M${round(x - 3)} ${y}H${round(x + 3)}M${x} ${round(y - 3)}V${round(y + 3)}`
const crosses = [
  grid(-105, -16), grid(225, -16), grid(225, 215), grid(-105, 215)
].map(corner).join('')

// Laptop: 140 × 92 base, 7 thick, lid up to z 100.
const LW = 140
const LD = 92
const LT = 7
const LH = 100
const lap = {
  a0: laptop(0, 0, 0), b0: laptop(LW, 0, 0), c0: laptop(LW, LD, 0), d0: laptop(0, LD, 0),
  a1: laptop(0, 0, LT), b1: laptop(LW, 0, LT), c1: laptop(LW, LD, LT), d1: laptop(0, LD, LT),
  topBack: [laptop(0, -6, LH), laptop(LW, -6, LH)],
  screenTop: laptop(0, 0, LH)
}
const keys = [
  ...[22, 34, 46].map((y) => segments([laptop(17, y, LT), laptop(123, y, LT)])),
  ...[48, 80, 112].map((x) => segments([laptop(x, 14, LT), laptop(x, 52, LT)]))
].join('')

// Desktop: 124 × 90 display on a column and flat foot, screen in the y-z plane.
const DW = 124
const DB = 42
const DT = 132
const DTH = 9
const dkr = {
  screenTop: desktop(0, 0, DT),
  front: [desktop(0, 0, DT), desktop(0, DW, DT), desktop(0, DW, DB), desktop(0, 0, DB)],
  top: [desktop(0, 0, DT), desktop(DTH, 0, DT), desktop(DTH, DW, DT), desktop(0, DW, DT)],
  side: [desktop(0, 0, DT), desktop(DTH, 0, DT), desktop(DTH, 0, DB), desktop(0, 0, DB)],
  foot0: [desktop(-14, 36, 0), desktop(36, 36, 0), desktop(36, 106, 0), desktop(-14, 106, 0)],
  foot1: [desktop(-14, 36, 6), desktop(36, 36, 6), desktop(36, 106, 6), desktop(-14, 106, 6)],
  neck0: [desktop(2, 56, 0), desktop(16, 56, 0), desktop(16, 74, 0), desktop(2, 74, 0)],
  neck1: [desktop(2, 56, 48), desktop(16, 56, 48), desktop(16, 74, 48), desktop(2, 74, 48)]
}

// One lime route on the shared axes: +x, -y, +x, then a short vertical drop.
// Keep the .hero-file transform and hero-transfer keyframes in style.css in sync.
const S = laptop(LW, 0, LH - 39)
const E = desktop(0, DW, DT - 28)
const A = [round(S[0] + 62 * CX), round(S[1] + 31)]
const B = [round(A[0] + 24 * CX), round(A[1] - 12)]
const C = [E[0], round(B[1] + ((E[0] - B[0]) * 0.5) / CX)]
const route = [S, A, B, C, E]
const routeData = segments(route)

export default function HeroScene() {
  return <figure className="hero-scene">
    <svg className="hero-art" viewBox="18 134 526 350" fill="none" aria-hidden="true">
      {/* construction plate */}
      <polygon points={points(plate)} fill="#0c0f11" stroke="#323b3e" strokeWidth="1.2"/>
      <path d={gridLines} stroke="#8fa296" strokeOpacity=".16" strokeWidth=".9"/>
      <path d={crosses} stroke="#71817a" strokeWidth="1.1" strokeOpacity=".9"/>

      {/* laptop */}
      <g strokeLinejoin="miter">
        <Face p={[lap.d1, lap.c1, lap.c0, lap.d0]} fill="#0d1113" stroke="#4c585c" strokeWidth="1.2"/>
        <Face p={[lap.c1, lap.b1, lap.b0, lap.c0]} fill="#111619" stroke="#566267" strokeWidth="1.2"/>
        <Face p={[lap.a1, lap.b1, lap.c1, lap.d1]} fill="#151b1e" stroke="#667377" strokeWidth="1.3"/>
        <path d={segments([lap.d1, lap.c1, lap.b1])} stroke="#e4e6da" strokeOpacity=".62" strokeWidth="1.4"/>

        {/* keyboard deck */}
        <Face p={[laptop(14, 12, LT), laptop(126, 12, LT), laptop(126, 54, LT), laptop(14, 54, LT)]}
          fill="#0c1012" stroke="#5d696d" strokeWidth="1.1"/>
        <path d={keys} stroke="#536065" strokeWidth="1"/>
        <Face p={[laptop(48, 47, LT), laptop(92, 47, LT), laptop(92, 53, LT), laptop(48, 53, LT)]}
          fill="#171d20" stroke="#5d696d" strokeWidth="1"/>
        <Face p={[laptop(52, 64, LT), laptop(88, 64, LT), laptop(88, 83, LT), laptop(52, 83, LT)]}
          fill="#101518" stroke="#556165" strokeWidth="1.1"/>

        {/* lid */}
        <Face p={[lap.screenTop, lap.topBack[0], lap.topBack[1], laptop(LW, 0, LH)]}
          fill="#1b2125" stroke="#687579" strokeWidth="1.3"/>
        <Face p={[laptop(LW, 0, LH), lap.topBack[1], laptop(LW, -6, LT), lap.b1]}
          fill="#151a1d" stroke="#687579" strokeWidth="1.3"/>
        <Face p={[laptop(0, 0, LT), lap.b1, laptop(LW, 0, LH), lap.screenTop]}
          fill="#0f1316" stroke="#c6cabf" strokeOpacity=".9" strokeWidth="1.4"/>
      </g>

      {/* laptop display */}
      <g transform={`matrix(${CX} 0.5 0 1 ${lap.screenTop[0]} ${lap.screenTop[1]})`}>
        <rect width={LW} height={LH - LT} fill="#0e1315" stroke="#b9c0b6" strokeWidth="1.3"/>
        <rect x="5" y="5" width="130" height="83" fill="#080b0d" stroke="#3f4a4d" strokeWidth="1.1"/>
        <text x="12" y="19" fill="#d5d9ce" fontFamily={mono} fontSize="11.5">~/Share</text>
        <rect className="hero-fine" x="123" y="11" width="4" height="4" fill="#98a29c"/>
        <path d="M5 23H135" stroke="#374246"/>
        <rect x="10" y="29" width="120" height="23" rx="2" fill="#1b2225" stroke="#9aa49c" strokeWidth="1"/>
        <path d="M17 34H24L27 37V46H17ZM24 34V37H27" stroke="#f0eee4" strokeWidth="1.2"/>
        <text x="33" y="44.5" fill="#f6f4ea" fontFamily={mono} fontSize="12.5" fontWeight="500">notes.md</text>
        <g className="hero-fine">
          <path d="M17 56H23L25.5 58.5V67H17ZM23 56V58.5H25.5" stroke="#9aa49e" strokeWidth="1.1"/>
          <text x="33" y="65" fill="#9aa49e" fontFamily={mono} fontSize="10.5">photo.jpg</text>
          <path d="M17 71H23L25.5 73.5V82H17ZM23 71V73.5H25.5" stroke="#74807b" strokeWidth="1.1"/>
          <text x="33" y="80" fill="#7b8782" fontFamily={mono} fontSize="10.5">todo.txt</text>
        </g>
      </g>

      {/* desktop stand */}
      <g strokeLinejoin="miter">
        <Face p={[dkr.foot1[3], dkr.foot1[2], dkr.foot0[2], dkr.foot0[3]]} fill="#0d1113" stroke="#4c585c" strokeWidth="1.2"/>
        <Face p={[dkr.foot1[2], dkr.foot1[1], dkr.foot0[1], dkr.foot0[2]]} fill="#111619" stroke="#4c585c" strokeWidth="1.2"/>
        <Face p={[dkr.neck1[3], dkr.neck1[2], dkr.neck0[2], dkr.neck0[3]]} fill="#0c1012" stroke="#4f5b5f" strokeWidth="1.2"/>
        <Face p={[dkr.neck1[1], dkr.neck1[2], dkr.neck0[2], dkr.neck0[1]]} fill="#13191c" stroke="#4f5b5f" strokeWidth="1.2"/>
        <Face p={dkr.foot1} fill="#171d20" stroke="#667377" strokeWidth="1.2"/>
        <path d={segments([dkr.foot1[3], dkr.foot1[2], dkr.foot1[1]])} stroke="#e4e6da" strokeOpacity=".55" strokeWidth="1.2"/>

        {/* monitor housing */}
        <Face p={dkr.top} fill="#1b2125" stroke="#687579" strokeWidth="1.3"/>
        <Face p={dkr.side} fill="#151a1d" stroke="#687579" strokeWidth="1.3"/>
        <Face p={dkr.front} fill="#0f1316" stroke="#c6cabf" strokeOpacity=".9" strokeWidth="1.4"/>
      </g>

      {/* desktop display */}
      <g transform={`matrix(${CX} -0.5 0 1 ${desktop(0, DW, DT)[0]} ${desktop(0, DW, DT)[1]})`}>
        <rect width={DW} height={DT - DB} fill="#0e1315" stroke="#b9c0b6" strokeWidth="1.3"/>
        <rect x="5" y="5" width="114" height="80" fill="#080b0d" stroke="#3f4a4d" strokeWidth="1.1"/>
        <text x="11" y="19" fill="#d5d9ce" fontFamily={mono} fontSize="11">desktop</text>
        <rect className="hero-fine" x="108" y="11" width="4" height="4" fill="#98a29c"/>
        <path d="M5 24H119" stroke="#374246"/>
        <rect x="10" y="30" width="104" height="26" rx="2" fill="#1b2225" stroke="#9aa49c" strokeWidth="1"/>
        <path d="M16 35H22L24.5 37.5V47H16ZM22 35V37.5H24.5" stroke="#f0eee4" strokeWidth="1.2"/>
        <text x="31" y="46.5" fill="#f6f4ea" fontFamily={mono} fontSize="12.5" fontWeight="500">notes.md</text>
        <path d="M99 43L102.5 46.5L109 39" stroke="#c9ef94" strokeWidth="1.7" strokeLinecap="round"/>
        <text className="hero-fine" x="11" y="73" fill="#a4ada6" fontFamily={mono} fontSize="10.5">from laptop</text>
      </g>

      {/* signal route and carried file */}
      <g strokeLinejoin="miter">
        <path d={routeData} stroke="#b4fb66" strokeOpacity=".9" strokeWidth="1.7"/>
        <circle cx={S[0]} cy={S[1]} r="3.4" fill="#090a0c" stroke="#b4fb66" strokeWidth="1.5"/>
        <circle cx={S[0]} cy={S[1]} r="1.3" fill="#b4fb66"/>
        <circle cx={E[0]} cy={E[1]} r="4" fill="#090a0c" stroke="#b4fb66" strokeWidth="1.5"/>
        <circle cx={E[0]} cy={E[1]} r="1.5" fill="#b4fb66"/>
        <g className="hero-file">
          <rect x="-48" y="-14" width="96" height="28" fill="#0b0e10" stroke="#b4fb66" strokeWidth="1.5"/>
          <path d="M-35 -8.5H-28L-24.5 -5V8.5H-35ZM-28 -8.5V-5H-24.5" stroke="#b4fb66" strokeWidth="1.2"/>
          <text x="-17" y="4.5" fill="#f4f2e8" fontFamily={mono} fontSize="12.5">notes.md</text>
        </g>
      </g>

      {/* drafting annotations */}
      <g fill="#a5aea8" fontFamily={mono} fontSize="12" letterSpacing="1.1">
        <text x="64" y="404">01 / LAPTOP</text>
        <text x="440" y="476">02 / DESKTOP</text>
      </g>
    </svg>

    <figcaption className="hero-caption">
      <span className="hero-command">
        <span className="hero-prompt" aria-hidden="true">$</span>
        <code>lantern get laptop:notes.md</code>
      </span>
      <span className="hero-outcome">
        <Check aria-hidden="true"/>
        <code>wrote notes.md (5 bytes) from laptop</code>
      </span>
    </figcaption>
  </figure>
}
