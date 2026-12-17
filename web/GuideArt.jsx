import { Download, Link2, Terminal } from 'lucide-react'

const symbols = [Terminal, Link2, Download]

export function StepMark({ index }) {
  const Symbol = symbols[index]
  return <svg className="step-mark" viewBox="0 0 100 76" fill="none" aria-hidden="true">
    <g className="step-block" stroke="currentColor" strokeLinejoin="round">
      <path d="M14 36 50 56 86 36V44L50 64 14 44Z" fill="var(--art-side, #151d1e)"/>
      <path d="M50 56V64"/>
      <path className="step-face" d="M14 36 50 16 86 36 50 56Z" fill="var(--art-grid, #1c2426)"/>
      <g transform="translate(50 36) matrix(1 .56 -1 .56 0 0)">
        <Symbol x="-11" y="-11" size={22} strokeWidth={2}/>
      </g>
    </g>
  </svg>
}

export function Manual() {
  return <svg className="manual" viewBox="0 0 340 192" fill="none" aria-hidden="true">
    <g transform="matrix(.866 .5 -.866 .5 170 92)" strokeLinejoin="round">
      <path d="M-82-59H82V59H-82Z" stroke="var(--accent)" fill="var(--art-side, #172619)"/>
      {[0, -5, -10].map(offset =>
        <g key={offset} transform={`translate(${offset} ${offset})`} stroke="var(--art-detail, #81908e)" fill="var(--art-side, #141a1d)">
          <path d="M0-49Q-19-62-77-54V54Q-18 46 0 59Q17 46 77 54V-54Q18-62 0-49Z"/>
          <path d="M0-49V59"/>
        </g>
      )}
      <g transform="translate(-10 -10)">
        <path d="M-62-36h36M-62-29h24M15-34h45M15-27h33" stroke="var(--accent)" strokeWidth="3"/>
        <path d="M-62-12h46M-62-4h41M-62 4h46M-62 12h31M-62 28h46M-62 36h38M15 28h46M15 36h36" stroke="var(--art-detail, #788582)" strokeWidth="2"/>
        <path d="M16-14H61V16H16Z" stroke="var(--art-detail, #687579)" fill="var(--art-paper, #0b1010)"/>
        <path d="m25-6 7 6-7 6M37 6h12" stroke="var(--accent)" strokeWidth="2"/>
        <path d="M51-55V-28L56-34 61-28V-55Z" fill="var(--accent)"/>
      </g>
    </g>
  </svg>
}
