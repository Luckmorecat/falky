import type { ReactNode } from 'react';
import './Icon.css';

const PATHS = {
  mic: <><rect x="9" y="3" width="6" height="11" rx="3" /><path d="M5.5 11.5a6.5 6.5 0 0 0 13 0M12 18v3" /></>,
  micOff: <path d="M15 9.5V6a3 3 0 0 0-5.6-1.5M9 9v2a3 3 0 0 0 4.6 2.5M5.5 11.5a6.5 6.5 0 0 0 10.4 5.2M18.5 11.5c0 .8-.1 1.5-.4 2.2M12 18v3M4 4l16 16" />,
  qr: <><rect x="3.500" y="3.500" width="6.500" height="6.500" rx="1.500" /><rect x="14" y="3.500" width="6.500" height="6.500" rx="1.500" /><rect x="3.500" y="14" width="6.500" height="6.500" rx="1.500" /><path d="M14 14h2.500v2.500M20.500 14v.01M14 20.500h.01M17.500 20.500h3v-3M6.750 6.750h.01M17.250 6.750h.01M6.750 17.250h.01" /></>,
  play: <path d="M8 5.800v12.400a1 1 0 0 0 1.500.900l9.800-6.200a1 1 0 0 0 0-1.800L9.500 4.900A1 1 0 0 0 8 5.800Z" />,
  speaker: <><path d="M11 5 6 9H3v6h3l5 4V5Z" /><path d="M15.500 9a4 4 0 0 1 0 6M18.500 6.500a7.500 7.500 0 0 1 0 11" /></>,
  person: <><circle cx="12" cy="8.500" r="4" /><path d="M4.500 20.500c.900-3.500 3.900-5.500 7.500-5.500s6.600 2 7.500 5.500" /></>,
  key: <><circle cx="8" cy="15" r="4.500" /><path d="m11.200 11.800 8.300-8.300M16.500 6.500l2.500 2.500M14 9l2 2" /></>,
  keyboard: <><rect x="2.500" y="6" width="19" height="12" rx="3" /><path d="M6.500 10h.01M10 10h.01M14 10h.01M17.500 10h.01M8 14.500h8" /></>,
  speakerOff: <><path d="M11 5 6 9H3v6h3l5 4V5Z" /><path d="m16 9 6 6m0-6-6 6" /></>,
  head: <><path d="M4 15v-3a8 8 0 0 1 16 0v3" /><rect x="3.5" y="14" width="4" height="6.5" rx="1.8" /><rect x="16.5" y="14" width="4" height="6.5" rx="1.8" /></>,
  headOff: <path d="M4 15v-3c0-1.500.4-2.900 1.100-4.100M8.300 4.900A8 8 0 0 1 20 12v3M3.500 16v2.700c0 1 .8 1.800 1.800 1.800h.4c1 0 1.800-.8 1.800-1.800V16a2 2 0 0 0-2-2 2 2 0 0 0-2 2ZM16.500 16.500v2.200c0 1 .8 1.800 1.800 1.800M3 3l18 18" />,
  screen: <><rect x="3" y="4.500" width="18" height="12.500" rx="3" /><path d="M9 20.500h6M12 13V8.500M9.500 10.500 12 8l2.500 2.500" /></>,
  camera: <><rect x="3" y="6" width="13" height="12" rx="3" /><path d="m16 10.500 5-3v9l-5-3" /></>,
  sliders: <><path d="M5 7h8M17 7h2M5 17h2M11 17h8" /><circle cx="15" cy="7" r="2" /><circle cx="9" cy="17" r="2" /></>,
  check: <path d="m5.500 12.500 4.500 4.500 8.500-9.500" />,
  x: <path d="M6 6l12 12M18 6 6 18" />,
  plus: <path d="M12 5.500v13M5.500 12h13" />,
  lock: <><rect x="5" y="10.500" width="14" height="10" rx="2.500" /><path d="M8.500 10.500V8a3.500 3.500 0 0 1 7 0v2.500" /></>,
  smile: <><circle cx="12" cy="12" r="8.500" /><path d="M8.500 14.200c.900 1.300 2.100 2 3.500 2s2.600-.7 3.500-2M9.200 9.700h.01M14.800 9.700h.01" /></>,
  knock: <><path d="M7 20.500V5.500a2 2 0 0 1 2-2h7a2 2 0 0 1 2 2v15" /><path d="M5 20.500h14" /><circle cx="14.500" cy="12.500" r=".9" /></>,
  reply: <path d="M10 6.500 4.500 12 10 17.500M5 12h9.500a5 5 0 0 1 5 5v1" />,
  edit: <path d="M15.500 5.500l3 3L9 18l-4 1 1-4 9.500-9.500Z" />,
  dots: <path d="M6 12h.01M12 12h.01M18 12h.01" strokeWidth={3} />,
  copy: <><rect x="8.5" y="8.5" width="11" height="11" rx="2.5" /><path d="M15.5 8.5V6.5a2 2 0 0 0-2-2h-7a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h2" /></>,
  trash: <><path d="M5 7h14M10 7V5h4v2M7 7l.8 11.200A2 2 0 0 0 9.800 20h4.400a2 2 0 0 0 2-1.800L17 7" /></>,
  chat: <path d="M12 4c4.700 0 8.500 3.300 8.500 7.500S16.700 19 12 19c-1 0-2-.15-2.900-.45L4.500 20l1.200-3.700C4.300 15 3.500 13.300 3.500 11.500 3.500 7.300 7.300 4 12 4Z" />,
  send: <path d="M12 19V6M6.500 11 12 5.500l5.500 5.500" />,
  down: <path d="M12 5v13M6.500 13 12 18.500l5.500-5.500" />,
  chevron: <path d="M6.500 9.500 12 15l5.500-5.500" />,
  expand: <path d="M4.500 9V4.500H9M15 4.500h4.500V9M19.500 15v4.500H15M9 19.500H4.500V15" />,
  image: <><rect x="3.500" y="4.500" width="17" height="15" rx="4" /><circle cx="9" cy="10" r="1.600" /><path d="m20 15.500-4.300-4.300a1.200 1.200 0 0 0-1.700 0L5 20" /></>,
  imageOff: <><path d="M8 4.500h8.500a4 4 0 0 1 4 4V16M20 20c-.8.300-1.600.500-2.500.500h-10a4 4 0 0 1-4-4v-10c0-.900.300-1.700.800-2.400M3 3l18 18" /><path d="m5 20 6-6" /></>,
  left: <path d="M14.500 6 8.500 12l6 6" />,
  right: <path d="m9.500 6 6 6-6 6" />,
  zoomIn: <><circle cx="11" cy="11" r="6.500" /><path d="m16 16 4.500 4.500M11 8.500v5M8.500 11h5" /></>,
  zoomOut: <><circle cx="11" cy="11" r="6.500" /><path d="m16 16 4.500 4.500M8.500 11h5" /></>,
  retry: <path d="M19.500 12a7.500 7.500 0 1 1-2.200-5.300M19.500 4.500v4h-4" />,
  collapse: <path d="M9 4.500V9H4.500M15 4.500V9h4.500M19.500 15H15v4.500M4.500 15H9v4.500" />,
} satisfies Record<string, ReactNode>;

export type IconName = keyof typeof PATHS;

export function Icon({ name, className = '' }: { name: IconName; className?: string }) {
  return (
    <svg className={`i ${className}`} viewBox="0 0 24 24" aria-hidden="true">
      {PATHS[name]}
    </svg>
  );
}
