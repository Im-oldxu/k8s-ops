import { useEffect, useRef } from 'react'
import type { ReactNode } from 'react'

export function PageHeading({ title, compact, children }: { title: string; compact?: boolean; children?: ReactNode }) {
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => {
    document.title = `${title} · KubeAtlas`
    heading.current?.focus({ preventScroll: true })
  }, [title])

  return (
    <div className={`masthead hero${compact ? ' account-heading' : ''}`}>
      <div className={compact ? 'hero-inner' : 'container hero-inner'}>
        <div className="hero-copy">
          <h1 id="page-title" ref={heading} tabIndex={-1}>{title}</h1>
          {children}
        </div>
        <div className="atlas-layers" aria-hidden="true">
          <span className="layer layer-bottom" />
          <span className="layer layer-middle" />
          <span className="layer layer-top" />
        </div>
      </div>
    </div>
  )
}
