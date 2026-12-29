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
const desktop = project(557.71, 347)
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

// The screen faces +x. Its casing and mount sit behind the display plane.
const DW = 156
const DB = 33
const DT = 135
const screenOrigin = desktop(0, DW, DT)

function Solid({ x, y, z, width, depth, height }) {
  const plane = level => [
    desktop(x, y, level), desktop(x + depth, y, level),
    desktop(x + depth, y + width, level), desktop(x, y + width, level)
  ]
  const bottom = plane(z)
  const top = plane(z + height)
  return <g stroke="var(--art-detail, #687579)" strokeLinejoin="round">
    <Face p={[top[3], top[2], bottom[2], bottom[3]]} fill="var(--art-grid, #20282b)"/>
    <Face p={[top[2], top[1], bottom[1], bottom[2]]} fill="var(--art-surface, #101518)"/>
    <Face p={top} fill="var(--art-grid, #1b2226)"/>
  </g>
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
    <svg className="hero-art" viewBox="18 134 568 328" fill="none" aria-hidden="true">
      {/* construction plate */}
      <polygon points={points(plate)} fill="var(--art-paper, #0c0f11)" stroke="var(--art-grid, #21292b)" strokeWidth="1.2"/>
      <path d={gridLines} stroke="var(--art-detail, #8fa296)" strokeOpacity=".09" strokeWidth=".9"/>

      {/* laptop */}
      <g strokeLinejoin="miter">
        <Face p={[lap.d1, lap.c1, lap.c0, lap.d0]} fill="var(--art-base, #0d1113)" stroke="var(--art-edge, #4c585c)" strokeWidth="1.2"/>
        <Face p={[lap.c1, lap.b1, lap.b0, lap.c0]} fill="var(--art-surface, #111619)" stroke="var(--art-detail, #566267)" strokeWidth="1.2"/>
        <Face p={[lap.a1, lap.b1, lap.c1, lap.d1]} fill="var(--art-side, #151b1e)" stroke="var(--art-detail, #667377)" strokeWidth="1.3"/>
        <path d={segments([lap.d1, lap.c1, lap.b1])} stroke="var(--art-ink, #e4e6da)" strokeOpacity=".62" strokeWidth="1.4"/>

        {/* keyboard deck */}
        <Face p={[laptop(14, 12, LT), laptop(126, 12, LT), laptop(126, 54, LT), laptop(14, 54, LT)]}
          fill="var(--art-base, #0c1012)" stroke="var(--art-detail, #5d696d)" strokeWidth="1.1"/>
        <path d={keys} stroke="var(--art-edge, #536065)" strokeWidth="1"/>
        <Face p={[laptop(48, 47, LT), laptop(92, 47, LT), laptop(92, 53, LT), laptop(48, 53, LT)]}
          fill="var(--art-side, #171d20)" stroke="var(--art-detail, #5d696d)" strokeWidth="1"/>
        <Face p={[laptop(52, 64, LT), laptop(88, 64, LT), laptop(88, 83, LT), laptop(52, 83, LT)]}
          fill="var(--art-surface, #101518)" stroke="var(--art-detail, #556165)" strokeWidth="1.1"/>

        {/* lid */}
        <Face p={[lap.screenTop, lap.topBack[0], lap.topBack[1], laptop(LW, 0, LH)]}
          fill="var(--art-grid, #1b2125)" stroke="var(--art-detail, #687579)" strokeWidth="1.3"/>
        <Face p={[laptop(LW, 0, LH), lap.topBack[1], laptop(LW, -6, LT), lap.b1]}
          fill="var(--art-side, #151a1d)" stroke="var(--art-detail, #687579)" strokeWidth="1.3"/>
        <Face p={[laptop(0, 0, LT), lap.b1, laptop(LW, 0, LH), lap.screenTop]}
          fill="var(--art-base, #0f1316)" stroke="var(--art-ink, #c6cabf)" strokeOpacity=".9" strokeWidth="1.4"/>
      </g>

      {/* laptop display */}
      <g transform={`matrix(${CX} 0.5 0 1 ${lap.screenTop[0]} ${lap.screenTop[1]})`}>
        <rect width={LW} height={LH - LT} fill="var(--art-base, #0e1315)" stroke="var(--art-ink, #b9c0b6)" strokeWidth="1.3"/>
        <rect x="5" y="5" width="130" height="83" fill="var(--art-paper, #080b0d)" stroke="var(--art-edge, #3f4a4d)" strokeWidth="1.1"/>
        <text x="12" y="19" fill="var(--art-ink, #d5d9ce)" fontFamily={mono} fontSize="11.5">~/Share</text>
        <rect className="hero-fine" x="123" y="11" width="4" height="4" fill="var(--art-detail, #98a29c)"/>
        <path d="M5 23H135" stroke="var(--art-edge, #374246)"/>
        <rect x="10" y="29" width="120" height="23" rx="2" fill="var(--art-grid, #1b2225)" stroke="var(--art-detail, #9aa49c)" strokeWidth="1"/>
        <path d="M17 34H24L27 37V46H17ZM24 34V37H27" stroke="var(--art-ink, #f0eee4)" strokeWidth="1.2"/>
        <text x="33" y="44.5" fill="var(--art-ink, #f6f4ea)" fontFamily={mono} fontSize="12.5" fontWeight="500">notes.md</text>
        <g className="hero-fine">
          <path d="M17 56H23L25.5 58.5V67H17ZM23 56V58.5H25.5" stroke="var(--art-detail, #9aa49e)" strokeWidth="1.1"/>
          <text x="33" y="65" fill="var(--art-detail, #9aa49e)" fontFamily={mono} fontSize="10.5">photo.jpg</text>
          <path d="M17 71H23L25.5 73.5V82H17ZM23 71V73.5H25.5" stroke="var(--art-detail, #74807b)" strokeWidth="1.1"/>
          <text x="33" y="80" fill="var(--art-detail, #7b8782)" fontFamily={mono} fontSize="10.5">todo.txt</text>
        </g>
      </g>

      {/* Monitor base, support, then housing in back-to-front order. */}
      <Solid x={-24} y={46} z={0} width={64} depth={41} height={4}/>
      <Solid x={-13} y={DW / 2 - 12} z={4} width={24} depth={12} height={52}/>
      <Solid x={-8} y={0} z={DB} width={DW} depth={8} height={DT - DB}/>
      <g transform={`matrix(${CX} -0.5 0 1 ${screenOrigin.join(' ')})`} fontFamily={mono}>
        <rect width={DW} height={DT - DB} fill="var(--art-side, #161c1f)" stroke="var(--art-ink, #cad2c9)" strokeWidth="1.3"/>
        <rect x="5" y="5" width="146" height="86" fill="var(--art-paper, #080b0d)" stroke="var(--art-edge, #475457)"/>
        <path d="M5 28H151M0 95H156" stroke="var(--art-edge, #374246)"/>
        <text x="15" y="21" fill="var(--art-ink, #d5d9ce)" fontSize="12">desktop</text>
        <circle cx="140" cy="17" r="2" fill="var(--art-detail, #99a8a2)"/>
        <rect x="14" y="36" width="128" height="28" rx="2" fill="var(--art-side, #151f19)" stroke="var(--art-detail, #768970)"/>
        <path d="M23 43H30L34 47V57H23ZM30 43V47H34" stroke="var(--art-ink, #f0eee4)" strokeWidth="1.2"/>
        <text x="43" y="55" fill="var(--art-ink, #f6f4ea)" fontSize="14">notes.md</text>
        <path d="m119 50 4 4 8-9" stroke="var(--accent)" strokeWidth="2"/>
        <text className="hero-fine" x="15" y="81" fill="var(--art-ink, #a4ada6)" fontSize="11">from laptop</text>
        <path d="M73 98H83" stroke="var(--art-ink, #a2afab)" strokeWidth="1.5"/>
      </g>

      {/* Keyboard on the same surface as the monitor foot. */}
      <Solid x={32} y={28} z={0} width={100} depth={32} height={4}/>
      <g stroke="var(--art-detail, #687579)" strokeWidth=".9">
        {[37, 44, 51, 58].map(x =>
          <path key={x} d={segments([desktop(x, 33, 4), desktop(x, 123, 4)])}/>
        )}
        {[43, 55, 67, 79, 91, 103, 115].map(y =>
          <path key={y} d={segments([desktop(37, y, 4), desktop(58, y, 4)])}/>
        )}
      </g>

      {/* signal route and carried file */}
      <g strokeLinejoin="miter">
        <path d={routeData} stroke="var(--accent)" strokeOpacity=".9" strokeWidth="1.7"/>
        <circle cx={S[0]} cy={S[1]} r="3.4" fill="var(--art-paper, #090a0c)" stroke="var(--accent)" strokeWidth="1.5"/>
        <circle cx={S[0]} cy={S[1]} r="1.3" fill="var(--accent)"/>
        <circle cx={E[0]} cy={E[1]} r="4" fill="var(--art-paper, #090a0c)" stroke="var(--accent)" strokeWidth="1.5"/>
        <circle cx={E[0]} cy={E[1]} r="1.5" fill="var(--accent)"/>
        <g className="hero-file">
          <rect x="-48" y="-14" width="96" height="28" fill="var(--art-paper, #0b0e10)" stroke="var(--accent)" strokeWidth="1.5"/>
          <path d="M-35 -8.5H-28L-24.5 -5V8.5H-35ZM-28 -8.5V-5H-24.5" stroke="var(--accent)" strokeWidth="1.2"/>
          <text x="-17" y="4.5" fill="var(--art-ink, #f4f2e8)" fontFamily={mono} fontSize="12.5">notes.md</text>
        </g>
      </g>

    </svg>

    <figcaption className="hero-caption">
      <span className="hero-command">
        <span className="hero-prompt" aria-hidden="true">$</span>
        <code>lantern get laptop:notes.md</code>
      </span>
      <span className="hero-outcome">
        <Check aria-hidden="true"/>
        <code>wrote notes.md (20 bytes) from laptop</code>
      </span>
    </figcaption>
  </figure>
}
