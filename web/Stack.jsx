export default function Stack() {
  return <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 560" fill="none">
    <defs>
      <path id="route" pathLength="100" d="M83 147v88l130 70 221 -40 116 64v84"/>
      <pattern id="grid" width="92" height="50" patternUnits="userSpaceOnUse">
        <path d="M0 0 92 50M0 50 92 0" stroke="#bce3cc" strokeOpacity=".15" strokeWidth=".8"/>
        <circle cx="46" cy="25" r="1.4" fill="#bce3cc" opacity=".4"/>
      </pattern>
      <radialGradient id="fade">
        <stop offset=".35" stopColor="white"/><stop offset="1" stopColor="white" stopOpacity="0"/>
      </radialGradient>
      <mask id="edges"><ellipse cx="320" cy="285" rx="338" ry="285" fill="url(#fade)"/></mask>
      <radialGradient id="bloom">
        <stop stopColor="#9aff45" stopOpacity=".63"/><stop offset="1" stopColor="#80ff24" stopOpacity="0"/>
      </radialGradient>
      <linearGradient id="metal">
        <stop stopColor="#58635d"/><stop offset=".035" stopColor="#24292a"/>
        <stop offset=".44" stopColor="#141719"/><stop offset=".5" stopColor="#4a514d"/>
        <stop offset=".55" stopColor="#202325"/><stop offset=".95" stopColor="#0b0d10"/><stop offset="1" stopColor="#575b5a"/>
      </linearGradient>
      <linearGradient id="surface" x2=".32" y2="1">
        <stop stopColor="#42494a"/><stop offset=".47" stopColor="#292e30"/><stop offset="1" stopColor="#111516"/>
      </linearGradient>
      <linearGradient id="light">
        <stop stopColor="#e6ffbd"/><stop offset=".08" stopColor="#88ed23"/><stop offset=".46" stopColor="#b6ff5f"/>
        <stop offset=".5" stopColor="#f4ffe0"/><stop offset=".55" stopColor="#c1ff73"/><stop offset=".94" stopColor="#74e51f"/><stop offset="1" stopColor="#eaffbc"/>
      </linearGradient>
      <filter id="blur" x="-50%" y="-100%" width="200%" height="300%"><feGaussianBlur stdDeviation="14"/></filter>
      <path id="plate" d="M-182 -13 -24 -99Q0 -112 24 -99L182 -13Q206 0 182 13L24 99Q0 112 -24 99L-182 13Q-206 0 -182 -13Z"/>
      <path id="rim" d="M-194 0H194V18Q194 25 182 31L24 117Q0 130 -24 117L-182 31Q-194 25 -194 18Z"/>
      <g id="slab">
        <use href="#rim" fill="url(#metal)" stroke="#747e76" strokeWidth=".8"/>
        <use href="#plate" fill="url(#surface)" stroke="#949f98" strokeWidth="1.2"/>
        <use href="#plate" transform="scale(.94)" stroke="#bec9ba" strokeOpacity=".23"/>
        <path d="M-161 36l35 19" stroke="#0b0c0c" strokeWidth="5" strokeLinecap="round"/>
        <path d="M-161 36l19 10" stroke="#b4fb66" strokeWidth="2.8" strokeLinecap="round"/>
        <path d="M135 52l2 -1m6 -3 2 -1m6 -3 2 -1" stroke="#c2ff85" strokeWidth="3.5" strokeLinecap="round"/>
      </g>
      <g id="cross" stroke="#acfd60"><path d="M-4 0H4M0 -4V4"/></g>
    </defs>
    <rect width="640" height="560" fill="url(#grid)" mask="url(#edges)"/>
    <ellipse className="glow" cx="320" cy="282" rx="299" ry="224" fill="url(#bloom)" opacity=".43"/>
    <g stroke="#b4fb66" strokeWidth="1.2">
      <path d="M83 147v88l130 70M550 413v-84l-116 -64" strokeDasharray="4 5"/>
      <circle cx="83" cy="235" r="4" fill="#b4fb66"/><circle cx="550" cy="329" r="4" fill="#b4fb66"/>
      <g strokeLinecap="round">
        <use href="#route" className="packet trail" strokeWidth="7" strokeOpacity=".34" strokeDasharray="3 110"/>
        <use href="#route" className="packet" stroke="#efffdc" strokeWidth="3" strokeDasharray="2 110"/>
      </g>
    </g>
    <use href="#cross" x="185" y="100"/><use href="#cross" x="538" y="175"/><use href="#cross" x="94" y="374"/>
    <use href="#cross" x="410" y="463"/>
    <g transform="translate(320 356)">
      <use href="#slab"/>
      <use href="#plate" transform="translate(0 -10) scale(.94)" fill="#89fd32" opacity=".58" filter="url(#blur)"/>
    </g>
    <g className="core" transform="translate(320 268)">
      <use href="#plate" fill="#9cff32" filter="url(#blur)"/>
      <use href="#rim" fill="url(#light)" stroke="#e4ffba"/>
      <use href="#plate" fill="#acff51" stroke="#f5ffe9" strokeWidth="2"/>
      <use href="#plate" transform="scale(.94)" stroke="#e8ffce"/>
      <use href="#plate" transform="translate(0 -10) scale(.9)" fill="#24490a" filter="url(#blur)"/>
    </g>
    <g className="top" transform="translate(320 177)">
      <use href="#rim" y="3" fill="#aaff45" filter="url(#blur)"/>
      <use href="#slab"/>
      <g transform="matrix(1 .54 -1 .54 0 0)" fill="#b4fb66">
        <path d="M-48 -29Q-48 -36 -41 -36H-15L-4 -25H41Q48 -25 48 -18V-12H-48Z"/>
        <rect x="-48" y="-7" width="96" height="47" rx="6"/>
      </g>
    </g>
  </svg>
}
