import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useControlId } from "../ui/identifiers";

export function Popover(p: any) {
  const [open, setOpen] = useState(false);
  const anchor = useRef<HTMLSpanElement>(null),
    bubble = useRef<HTMLDivElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout>>();
  const id = useControlId("popover");
  const hover = p.trigger === "hover";
  const show = () => {
    clearTimeout(timer.current);
    setOpen(true);
  };
  const hide = () => {
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setOpen(false), 160);
  };
  useLayoutEffect(() => () => clearTimeout(timer.current), []);
  useLayoutEffect(() => {
    const target = anchor.current,
      panel = bubble.current;
    if (!open || !target || !panel) return;
    if (typeof panel.showPopover === "function") {
      panel.setAttribute("popover", "manual");
      if (!panel.matches(":popover-open")) panel.showPopover();
    }
    const edge = 12,
      gap = 10,
      rect = target.getBoundingClientRect(),
      bounds = panel.getBoundingClientRect();
    const width = document.documentElement.clientWidth,
      height = document.documentElement.clientHeight;
    const below =
      height - rect.bottom >= bounds.height + gap ||
      rect.top < bounds.height + gap;
    panel.style.left =
      Math.max(edge, Math.min(rect.left, width - bounds.width - edge)) + "px";
    panel.style.top =
      Math.max(
        edge,
        Math.min(
          below ? rect.bottom + gap : rect.top - bounds.height - gap,
          height - bounds.height - edge,
        ),
      ) + "px";
    function outside(event: Event) {
      if (
        !panel?.contains(event.target as Node) &&
        !target?.contains(event.target as Node)
      )
        setOpen(false);
    }
    function scroll(event: Event) {
      if (!panel?.contains(event.target as Node)) setOpen(false);
    }
    function key(event: KeyboardEvent) {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        setOpen(false);
      }
    }
    const resize = () => setOpen(false);
    document.addEventListener("pointerdown", outside, true);
    document.addEventListener("keydown", key, true);
    window.addEventListener("scroll", scroll, true);
    window.addEventListener("resize", resize);
    return () => {
      document.removeEventListener("pointerdown", outside, true);
      document.removeEventListener("keydown", key, true);
      window.removeEventListener("scroll", scroll, true);
      window.removeEventListener("resize", resize);
    };
  }, [open, p.content]);
  return (
    <>
      <span
        ref={anchor}
        className="dk-popover-trigger"
        tabIndex={0}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onMouseEnter={hover ? show : undefined}
        onMouseLeave={hover ? hide : undefined}
        onFocus={hover ? show : undefined}
        onBlur={(event) => {
          if (!bubble.current?.contains(event.relatedTarget as Node)) hide();
        }}
        onClick={!hover ? () => setOpen(!open) : undefined}
        onKeyDown={(event) => {
          if (
            event.target === event.currentTarget &&
            ["Enter", " "].includes(event.key)
          ) {
            event.preventDefault();
            setOpen(!open);
          }
        }}
      >
        {p.children}
      </span>
      {open &&
        createPortal(
          <div
            id={id}
            ref={bubble}
            className="dk-popover dk-popover-layer"
            role="dialog"
            aria-label={p.header || "详情"}
            style={{ width: p.width || 360 }}
            onMouseEnter={() => clearTimeout(timer.current)}
            onMouseLeave={hover ? hide : undefined}
            onFocus={() => clearTimeout(timer.current)}
            onBlur={(event) => {
              if (!event.currentTarget.contains(event.relatedTarget as Node))
                hide();
            }}
          >
            {p.header && (
              <strong className="dk-popover-heading">{p.header}</strong>
            )}
            {p.content}
          </div>,
          anchor.current?.closest("dialog[open]") || document.body,
        )}
    </>
  );
}
