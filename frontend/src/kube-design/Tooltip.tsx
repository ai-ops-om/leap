import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useControlId } from "../ui/identifiers";

type TriggerProps = {
  "aria-describedby"?: string;
  onMouseEnter: (event: React.MouseEvent<Element>) => void;
  onMouseLeave: () => void;
  onFocus: (event: React.FocusEvent<Element>) => void;
  onBlur: () => void;
};

type Props = {
  content: ReactNode;
  children?: ReactNode;
  className?: string;
  style?: React.CSSProperties;
  placement?: "top" | "bottom";
  overflowOnly?: boolean;
  renderTrigger?: (props: TriggerProps) => ReactNode;
};

export function Tooltip({
  content,
  children,
  className,
  style,
  placement = "top",
  overflowOnly = false,
  renderTrigger,
}: Props) {
  const id = useControlId("tooltip");
  const [anchor, setAnchor] = useState<Element | null>(null);
  const bubble = useRef<HTMLSpanElement>(null);
  const hovered = useRef(false);
  const focused = useRef(false);
  const hasContent = content != null && content !== "" && content !== false;

  function open(element: Element) {
    if (
      !hasContent ||
      (overflowOnly && element.scrollWidth <= element.clientWidth)
    )
      return;
    setAnchor(element);
  }

  useLayoutEffect(() => {
    const element = bubble.current;
    if (!anchor || !element) return;
    // The top layer keeps tooltips above scroll containers and native dialogs.
    if (typeof element.showPopover === "function") {
      element.setAttribute("popover", "manual");
      if (!element.matches(":popover-open")) element.showPopover();
    }
    const edge = 8;
    const gap = 12;
    const rect = anchor.getBoundingClientRect();
    const center = (rect.left + rect.right) / 2;
    const { width, height } = element.getBoundingClientRect();
    const viewport = document.documentElement;
    const spaceAbove = rect.top - edge;
    const spaceBelow = viewport.clientHeight - rect.bottom - edge;
    const needed = height + gap;
    const below =
      placement === "bottom"
        ? spaceBelow >= needed ||
          (spaceAbove < needed && spaceBelow > spaceAbove)
        : spaceAbove < needed &&
          (spaceBelow >= needed || spaceBelow > spaceAbove);
    const left = Math.max(
      edge,
      Math.min(center - width / 2, viewport.clientWidth - width - edge),
    );
    const top = below ? rect.bottom + gap : rect.top - height - gap;
    element.style.left = left + "px";
    element.style.top =
      Math.max(edge, Math.min(top, viewport.clientHeight - height - edge)) +
      "px";
    element.style.setProperty(
      "--dk-tooltip-arrow",
      Math.max(12, Math.min(center - left, width - 12)) + "px",
    );
    element.dataset.placement = below ? "bottom" : "top";

    function close() {
      setAnchor(null);
    }
    function onKey(event: KeyboardEvent) {
      if (event.key === "Escape") {
        event.preventDefault();
        close();
      }
    }
    window.addEventListener("scroll", close, true);
    window.addEventListener("resize", close);
    document.addEventListener("pointerdown", close, true);
    document.addEventListener("keydown", onKey, true);
    return () => {
      window.removeEventListener("scroll", close, true);
      window.removeEventListener("resize", close);
      document.removeEventListener("pointerdown", close, true);
      document.removeEventListener("keydown", onKey, true);
    };
  }, [anchor, content, placement]);

  const triggerProps: TriggerProps = {
    "aria-describedby": anchor && hasContent ? id : undefined,
    onMouseEnter: (event) => {
      hovered.current = true;
      open(event.currentTarget);
    },
    onMouseLeave: () => {
      hovered.current = false;
      if (!focused.current) setAnchor(null);
    },
    onFocus: (event) => {
      if (!event.target.matches(":focus-visible")) return;
      focused.current = true;
      open(event.currentTarget);
    },
    onBlur: () => {
      focused.current = false;
      if (!hovered.current) setAnchor(null);
    },
  };
  return (
    <>
      {renderTrigger ? (
        renderTrigger(triggerProps)
      ) : (
        <span
          {...triggerProps}
          className={
            [className, overflowOnly && "dk-tooltip-truncated"]
              .filter(Boolean)
              .join(" ") || undefined
          }
          style={style}
          tabIndex={hasContent ? 0 : undefined}
        >
          {children}
        </span>
      )}
      {anchor &&
        hasContent &&
        createPortal(
          <span id={id} ref={bubble} className="dk-tooltip" role="tooltip">
            {content}
          </span>,
          anchor.closest("dialog[open]") || document.body,
        )}
    </>
  );
}
