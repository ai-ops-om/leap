import React, { useLayoutEffect, useRef, useState } from "react";
import { useControlId } from "../ui/identifiers";
import * as KD from "@kubed/design-components";
import { CheckmarkIcon } from "react-hot-toast";
import { Button, Icon, eventDetail } from "./primitives";

const sizes: Record<string, number> = {
  xxs: 2,
  xs: 4,
  s: 8,
  m: 12,
  l: 16,
  xl: 24,
  xxl: 32,
};
const sides = ["top", "right", "bottom", "left"] as const;
export function Box(p: any) {
  const tag = p.variant || "div";
  const style: React.CSSProperties = {
    textAlign: p.textAlign,
    fontWeight: p.fontWeight,
  };
  for (const property of ["padding", "margin"] as const) {
    if (typeof p[property] === "string") style[property] = sizes[p[property]];
    else
      for (const side of sides) {
        const key = (property +
          side[0].toUpperCase() +
          side.slice(1)) as keyof React.CSSProperties;
        if (p[property]?.[side])
          Object.assign(style, { [key]: sizes[p[property][side]] });
      }
  }
  return React.createElement(
    tag,
    {
      className: [
        "dk-box",
        p.fontSize && "dk-" + p.fontSize,
        p.color && "dk-" + p.color,
      ]
        .filter(Boolean)
        .join(" "),
      style,
    },
    p.children,
  );
}
export function SpaceBetween(p: any) {
  return (
    <div
      className={"dk-space dk-space-" + (p.direction || "vertical")}
      style={{ gap: sizes[p.size] ?? 12 }}
    >
      {p.children}
    </div>
  );
}
export function Header(p: any) {
  const Heading: "h1" | "h2" | "h3" =
    p.variant === "h1" ? "h1" : p.variant === "h3" ? "h3" : "h2";
  return (
    <div className="dk-header">
      {p.iconName && (
        <span className="dk-header-icon">
          <Icon name={p.iconName} size={p.iconSize ?? "big"} />
        </span>
      )}
      <div className="dk-header-title">
        <Heading>
          {p.children}
          {p.counter && <span className="dk-counter"> {p.counter}</span>}
          {p.info}
        </Heading>
        {p.description && <div className="dk-description">{p.description}</div>}
      </div>
      {p.actions && <div className="dk-header-actions">{p.actions}</div>}
    </div>
  );
}
export function Container(p: any) {
  return (
    <section className="dk-card" data-slot="card">
      {p.header && (
        <header className="dk-card-header" data-slot="card-header">
          {p.header}
        </header>
      )}
      <div className="dk-card-body">{p.children}</div>
      {p.footer && <footer className="dk-card-footer">{p.footer}</footer>}
    </section>
  );
}
export function KeyValuePairs(p: any) {
  return (
    <dl
      className="dk-key-values"
      style={{
        gridTemplateColumns: `repeat(${p.columns || 1}, minmax(0, 1fr))`,
      }}
    >
      {(p.items || []).map((item: any, index: number) => (
        <div key={index}>
          <dt>{item.label}</dt>
          <dd>{item.value}</dd>
        </div>
      ))}
    </dl>
  );
}
export function Grid(p: any) {
  return (
    <div className="dk-grid">
      {React.Children.map(p.children, (child, index) => {
        const definition = p.gridDefinition?.[index];
        const columns =
          typeof definition?.colspan === "number"
            ? definition.colspan
            : (definition?.colspan?.default ?? 12);
        return <div style={{ gridColumn: `span ${columns}` }}>{child}</div>;
      })}
    </div>
  );
}
export function ColumnLayout(p: any) {
  return (
    <div
      className="dk-column-layout"
      style={{
        gridTemplateColumns: `repeat(${p.columns || 1}, minmax(0, 1fr))`,
      }}
    >
      {p.children}
    </div>
  );
}
export function Form(p: any) {
  return (
    <div className="dk-form">
      {p.header}
      {p.errorText && <div role="alert">{p.errorText}</div>}
      {p.children}
      {p.actions}
    </div>
  );
}
export function FormField(p: any) {
  const generatedId = useControlId("field");
  const host = useRef<HTMLDivElement>(null);
  const [target, setTarget] = useState<string>();
  useLayoutEffect(() => {
    const controls = host.current?.querySelectorAll<HTMLElement>(
      'input:not([type="hidden"]):not([hidden]), textarea, select, button[role="switch"]',
    );
    const next =
      controls?.length === 1 ? controls[0].id || undefined : undefined;
    if (next !== target) setTarget(next);
  });
  const labelId = (p.controlId || generatedId) + "-label";
  const Label = target ? "label" : "span";
  return (
    <div
      ref={host}
      className="dk-field"
      role={p.label && !target ? "group" : undefined}
      aria-labelledby={p.label && !target ? labelId : undefined}
    >
      {p.label && (
        <Label className="dk-field-label" id={labelId} htmlFor={target}>
          {p.label}
          {p.info}
        </Label>
      )}
      {p.description && <div className="dk-description">{p.description}</div>}
      {p.children}
      {p.constraintText && (
        <div className="dk-description">{p.constraintText}</div>
      )}
      {p.errorText && (
        <div className="dk-text-status-error" id={p.errorId} role="alert">
          {p.errorText}
        </div>
      )}
    </div>
  );
}
export function ExpandableSection(p: any) {
  const [local, setLocal] = useState(!!p.defaultExpanded);
  const expanded = p.expanded ?? local;
  return (
    <section className="dk-expand">
      <KD.Collapse
        activeKey={expanded ? ["content"] : []}
        onChange={(keys: string[]) => {
          setLocal(keys.length > 0);
          p.onChange?.(eventDetail({ expanded: keys.length > 0 }));
        }}
      >
        <KD.Collapse.CollapseItem
          key="content"
          label={
            <div className="dk-expand-heading">
              <button
                type="button"
                className="dk-expand-title"
                aria-expanded={expanded}
              >
                {p.headerText || p.header}
                {p.headerCounter && (
                  <span className="dk-counter"> {p.headerCounter}</span>
                )}
              </button>
              {p.headerActions && (
                <div
                  className="dk-expand-actions"
                  onClick={(event) => event.stopPropagation()}
                >
                  {p.headerActions}
                </div>
              )}
            </div>
          }
        >
          {p.children}
        </KD.Collapse.CollapseItem>
      </KD.Collapse>
    </section>
  );
}
function useModalVisibility(visible: boolean, initialFocus?: string) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (visible && !element.open) {
      element.showModal();
      if (initialFocus)
        element.querySelector<HTMLElement>(initialFocus)?.focus();
    } else if (!visible && element.open) {
      element.close();
    }
  }, [visible, initialFocus]);
  return dialog;
}
export function Modal(p: any) {
  const dialog = useModalVisibility(p.visible);
  const dismiss = (reason: string) => p.onDismiss?.(eventDetail({ reason }));
  useLayoutEffect(() => {
    const element = dialog.current;
    const cancel = (event: Event) => {
      event.preventDefault();
      p.onDismiss?.(eventDetail({ reason: "keyboard" }));
    };
    element?.addEventListener("cancel", cancel);
    return () => element?.removeEventListener("cancel", cancel);
  }, [p.onDismiss]);
  return (
    <dialog
      ref={dialog}
      className="dk-modal"
      aria-label={
        p.ariaLabel || (typeof p.header === "string" ? p.header : "详情")
      }
      style={{
        width:
          p.width ??
          (p.size === "max"
            ? "calc(100vw - 48px)"
            : p.size === "x-large"
              ? 1040
              : p.size === "large"
                ? 960
                : p.size === "small"
                  ? 460
                  : 720),
      }}
      onClick={(e) => {
        if (e.target === e.currentTarget) dismiss("overlay");
      }}
    >
      <section className="dk-modal-surface">
        <header className="dk-modal-header">
          <div
            className={
              p.headerIconName ? "dk-modal-title-with-icon" : undefined
            }
          >
            {p.headerIconName && <Icon name={p.headerIconName} />}
            {p.header}
          </div>
          {!p.hideDismissButton && (
            <Button
              variant="icon"
              iconName="close"
              iconSize={p.closeIconSize ?? 24}
              ariaLabel={p.closeAriaLabel || "关闭"}
              onClick={() => dismiss("closeButton")}
            />
          )}
        </header>
        <div className="dk-modal-body">{p.children}</div>
        {p.footer && <footer className="dk-modal-footer">{p.footer}</footer>}
      </section>
    </dialog>
  );
}
export function Drawer(p: any) {
  const dialog = useModalVisibility(p.visible, ".dk-drawer-close");
  const dismiss = (reason: string) =>
    p.onDismiss ? p.onDismiss(eventDetail({ reason })) : p.onClose?.();
  // React 16 does not forward the native dialog cancel event.
  useLayoutEffect(() => {
    const element = dialog.current;
    const cancel = (event: Event) => {
      event.preventDefault();
      dismiss("keyboard");
    };
    element?.addEventListener("cancel", cancel);
    return () => element?.removeEventListener("cancel", cancel);
  }, [p.onClose, p.onDismiss]);
  return (
    <dialog
      id={p.id}
      ref={dialog}
      className={
        p.className ? "dk-drawer-dialog " + p.className : "dk-drawer-dialog"
      }
      aria-label={
        p.ariaLabel || (typeof p.header === "string" ? p.header : "详情")
      }
      style={{ width: p.width }}
      onClick={(event) => {
        if (event.target === event.currentTarget) dismiss("overlay");
      }}
    >
      <section className="dk-drawer">
        <header className="dk-drawer-header">
          <strong className="dk-drawer-title">
            {p.headerIconName && <Icon name={p.headerIconName} />}
            {p.header}
          </strong>
          <div className="dk-drawer-actions">
            {!p.hideDismissButton && (
              <Button
                variant="icon"
                className="dk-drawer-close"
                iconName="close"
                iconSize={p.closeIconSize ?? 24}
                ariaLabel={p.closeAriaLabel || "关闭"}
                onClick={() => dismiss("closeButton")}
              />
            )}
          </div>
        </header>
        {p.context && <div className="dk-drawer-context">{p.context}</div>}
        <div className="dk-drawer-content">{p.children}</div>
        {p.footer && <footer className="dk-drawer-footer">{p.footer}</footer>}
      </section>
    </dialog>
  );
}
export function ChatBubble(p: any) {
  return (
    <div className={`dk-chat dk-chat-${p.type}`} aria-label={p.ariaLabel}>
      {p.avatar}
      <div className="dk-chat-body">{p.children}</div>
    </div>
  );
}
export function Avatar(p: any) {
  return (
    <span className="dk-avatar" aria-label={p.ariaLabel}>
      <Icon name={p.iconName} size={p.size} />
    </span>
  );
}
export function Flashbar(p: any) {
  const icons: Record<string, string> = {
    error: "status-negative",
    warning: "status-warning",
    info: "information",
  };
  return (
    <div className="dk-flashbar">
      {(p.items || []).map((item: any) => (
        <div className="dk-notification" data-tone={item.type} key={item.id}>
          <span className="dk-notification-indicator" aria-hidden="true">
            {item.type === "success" ? (
              <CheckmarkIcon
                className="dk-notification-check"
                primary="var(--dk-notification-icon)"
                secondary="#fff"
              />
            ) : (
              <Icon
                name={icons[item.type] || icons.info}
                size={24}
                color={{
                  primary: "#fff",
                  secondary: "var(--dk-notification-icon)",
                }}
              />
            )}
          </span>
          <div
            className="dk-notification-content"
            role={item.type === "error" ? "alert" : "status"}
          >
            {item.content}
          </div>
          {item.dismissible && (
            <Button
              variant="icon"
              iconName="close"
              ariaLabel={item.dismissLabel}
              onClick={item.onDismiss}
            />
          )}
        </div>
      ))}
    </div>
  );
}
