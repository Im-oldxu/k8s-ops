const paths = {
  box: 'm12 2.5 8.5 4.8v9.4L12 21.5l-8.5-4.8V7.3L12 2.5Zm-8 5 8 4.5 8-4.5M12 12v9',
  layers: 'm12 3 9 5-9 5-9-5 9-5Zm-8 9 8 4.5 8-4.5m-16 4.5 8 4.5 8-4.5',
  network: 'M9 3h6v5H9zM2 16h6v5H2zm14 0h6v5h-6zM12 8v4M5 16v-4h14v4',
  nodes: 'M4 3h16v7H4zM4 14h16v7H4zM7.5 6.5h.1m-.1 11h.1M15 6.5h2m-2 11h2',
  sliders: 'M4 6h6m4 0h6M4 12h10m4 0h2M4 18h2m4 0h10M10 3v6m4 0v6M6 15v6',
  search: 'M16.5 10a6.5 6.5 0 1 1-13 0 6.5 6.5 0 0 1 13 0ZM15 15l6 6',
  chevron: 'm9 5 7 7-7 7',
  down: 'm6 9 6 6 6-6',
  plus: 'M12 5v14M5 12h14',
  filter: 'M3 5h18l-7 8v6l-4 2v-8L3 5Z',
  check: 'm5 12 4 4L19 6',
  scope: 'M3 8V4h5m8 0h5v4m0 8v4h-5m-8 0H3v-4m6-4h6m-3-3v6',
  terminal: 'M3 5h18v14H3zM6 9l3 3-3 3m5 0h4',
  bell: 'M5 17h14c-1.8-1.5-2-3-2-6a5 5 0 0 0-10 0c0 3-.2 4.5-2 6Zm5 3a2 2 0 0 0 4 0',
  release: 'M12 16V3m-5 5 5-5 5 5M4 14v6h16v-6',
  overview: 'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
  globe: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM3 12h18M12 3c5.3 5 5.3 13 0 18-5.3-5-5.3-13 0-18Z',
  database: 'M20 6c0 2-3.6 3.5-8 3.5S4 8 4 6s3.6-3.5 8-3.5S20 4 20 6ZM4 6v12c0 2 3.6 3.5 8 3.5s8-1.5 8-3.5V6M4 12c0 2 3.6 3.5 8 3.5s8-1.5 8-3.5',
  clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM12 7v5l3.5 2',
  refresh: 'M20 9a8 8 0 0 0-13.6-3L3 9m0-5v5h5m-4 6a8 8 0 0 0 13.6 3L21 15m0 5v-5h-5',
  clusters: 'm12 3 9 5-9 5-9-5 9-5Zm-9 9 9 5 9-5M3 16l9 5 9-5',
  groups: 'M15 8a3 3 0 1 1-6 0 3 3 0 0 1 6 0ZM5 20v-2a4 4 0 0 1 4-4h6a4 4 0 0 1 4 4v2M17.5 5.5a3 3 0 0 1 0 5.5M19 14a4 4 0 0 1 3 4',
  activity: 'M2 12h5l3-8 4 16 3-8h5',
  warning: 'm12 3 10 18H2L12 3Zm0 6v5m0 3v.4',
  key: 'M14 3a6 6 0 0 0-5.5 8.4L3 17v4h4v-3h3l2.6-2.6A6 6 0 1 0 14 3Zm2 4h.01',
  account: 'M16 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM4 21v-2a5 5 0 0 1 5-5h6a5 5 0 0 1 5 5v2',
  menu: 'M3 6h18M3 12h18M3 18h18',
  close: 'm6 6 12 12M18 6 6 18',
}

export function Icon({ name }: { name: keyof typeof paths }) {
  return (
    <svg className="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d={paths[name]} />
    </svg>
  )
}
