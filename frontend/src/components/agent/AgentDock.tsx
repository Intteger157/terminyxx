import { useEffect, useRef, useState, type ReactNode } from 'react';

const WIDTH_KEY = 'terminyxx.agentWidth';
const DEFAULT_WIDTH = 360;
const MIN_WIDTH = 280;
const TERMINAL_SPACE = 320;

function readWidth() {
  try {
    const saved = Number(localStorage.getItem(WIDTH_KEY));
    if (Number.isSafeInteger(saved) && saved >= MIN_WIDTH) return saved;
  } catch {
    // Storage unavailable.
  }
  return DEFAULT_WIDTH;
}

type Props = { visible: boolean; sidebarWidth: number; children: ReactNode };

// All SSH panes share the same width, even while their chats are hidden.
export function AgentDock({ visible, sidebarWidth, children }: Props) {
  const [preferred, setPreferred] = useState(readWidth);
  const [windowWidth, setWindowWidth] = useState(window.innerWidth);
  const drag = useRef<{ id: number; x: number; width: number } | null>(null);
  const max = Math.max(MIN_WIDTH, windowWidth - sidebarWidth - TERMINAL_SPACE - 16);
  const width = Math.min(max, preferred);
  const resize = (value: number) => setPreferred(Math.max(MIN_WIDTH, Math.min(max, Math.round(value))));

  useEffect(() => {
    const update = () => setWindowWidth(window.innerWidth);
    window.addEventListener('resize', update);
    return () => window.removeEventListener('resize', update);
  }, []);
  useEffect(() => {
    const timer = window.setTimeout(() => {
      try { localStorage.setItem(WIDTH_KEY, String(preferred)); } catch { /* Storage unavailable. */ }
    }, 150);
    return () => window.clearTimeout(timer);
  }, [preferred]);

  return (
    <div hidden={!visible} className="relative shrink-0 mr-2" style={{ width }}>
      <div role="separator" aria-label="Agent chat width" aria-orientation="vertical" tabIndex={0}
        aria-valuemin={MIN_WIDTH} aria-valuemax={max} aria-valuenow={width}
        className="group absolute inset-y-0 -left-2 w-2.5 z-20 cursor-col-resize touch-none select-none"
        title="Drag to resize · double-click to reset"
        onPointerDown={(e) => {
          if (e.button !== 0 || !e.isPrimary) return;
          e.preventDefault();
          e.currentTarget.setPointerCapture(e.pointerId);
          drag.current = { id: e.pointerId, x: e.clientX, width };
        }}
        onPointerMove={(e) => {
          const start = drag.current;
          if (start?.id === e.pointerId) resize(start.width + start.x - e.clientX);
        }}
        onLostPointerCapture={() => { drag.current = null; }}
        onDoubleClick={() => setPreferred(DEFAULT_WIDTH)}
        onKeyDown={(e) => {
          if (e.key === 'ArrowLeft') resize(width + 16);
          else if (e.key === 'ArrowRight') resize(width - 16);
          else if (e.key === 'Home') resize(MIN_WIDTH);
          else if (e.key === 'End') resize(max);
          else return;
          e.preventDefault();
          e.stopPropagation();
        }}>
        <span className="absolute top-1/2 -translate-y-1/2 left-[3px] h-8 w-0.5 rounded-full bg-border-strong" />
        <span className="absolute inset-y-2 left-[3px] w-0.5 rounded-full bg-transparent group-hover:bg-accent/60 group-active:bg-accent group-focus-visible:bg-accent transition-colors" />
      </div>
      {children}
    </div>
  );
}
