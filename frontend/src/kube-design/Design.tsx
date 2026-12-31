import { forwardRef, useImperativeHandle, useRef } from "react";
import {
  Button,
  ButtonDropdown,
  Checkbox,
  Icon,
  Link,
  Popover,
  RadioButton,
  StatusIndicator,
  Toggle,
} from "./catalog";

const inline = new Set([
  Button,
  ButtonDropdown,
  Checkbox,
  Icon,
  Link,
  Popover,
  RadioButton,
  StatusIndicator,
  Toggle,
]);
export const Design = forwardRef<any, any>(function Design(
  { component: Component, properties, className, style, id, ...slots },
  ref,
) {
  const host = useRef<HTMLElement>(null);
  useImperativeHandle(
    ref,
    () => ({
      focus: () =>
        host.current
          ?.querySelector<HTMLElement>("input,textarea,button")
          ?.focus(),
      select: () =>
        host.current
          ?.querySelector<HTMLInputElement>("input,textarea")
          ?.select(),
    }),
    [],
  );
  const Host = inline.has(Component) ? "span" : "div";
  return (
    <Host
      ref={host as any}
      className={className}
      style={style}
      id={id}
      data-kube-component={Component.displayName || Component.name}
    >
      <Component {...properties} {...slots} />
    </Host>
  );
});
