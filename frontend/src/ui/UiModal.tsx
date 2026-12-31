import { useEffect, useRef } from "react";
import {
  Container,
  Header,
  Modal,
  Drawer,
  Button,
} from "../kube-design/catalog";

function measure(value: unknown) {
  if (typeof value === "string" && /^(?:calc|min|max|clamp)\(/.test(value))
    return value;
  const number =
    typeof value === "number"
      ? value
      : Number.parseInt(String(value || ""), 10);
  return Number.isFinite(number) ? number : undefined;
}
export function UiDialog(p: any) {
  const reported = useRef(false);
  const timer = useRef<ReturnType<typeof setTimeout>>();
  function finish() {
    if (reported.current) return;
    reported.current = true;
    p.onUpdateModelValue?.(false);
    p.onClose?.();
    clearTimeout(timer.current);
    timer.current = setTimeout(() => p.onClosed?.(), 160);
  }
  useEffect(() => {
    if (p.modelValue) {
      reported.current = false;
      clearTimeout(timer.current);
    } else if (p.onClosed && !reported.current) {
      reported.current = true;
      timer.current = setTimeout(() => p.onClosed?.(), 160);
    }
  }, [p.modelValue]);
  useEffect(() => () => clearTimeout(timer.current), []);
  function dismiss(reason: string) {
    if (reason === "overlay" && p.closeOnClickModal === false) return;
    if (reason === "keyboard" && p.closeOnPressEscape === false) return;
    if (p.beforeClose) p.beforeClose(finish);
    else finish();
  }
  const body = (
    <div className="ui-dialog__body">
      {p.destroyOnClose && !p.modelValue ? null : p.children}
    </div>
  );
  const footer =
    p.footer ??
    (p.drawer ? (
      <Button onClick={() => dismiss("closeButton")}>关闭</Button>
    ) : undefined);
  const Surface = p.drawer ? Drawer : Modal;
  return (
    <div
      className={["ui-modal", p.drawer ? "ui-drawer" : "ui-dialog", p.className]
        .filter(Boolean)
        .join(" ")}
    >
      {p.page ? (
        <>
          <Container
            header={p.header || <Header variant="h2">{p.title}</Header>}
          >
            {body}
          </Container>
          {p.footer && (
            <footer className="management-page-footer">{p.footer}</footer>
          )}
        </>
      ) : (
        <Surface
          visible={!!p.modelValue}
          header={p.header || p.title || "详情"}
          ariaLabel={
            p["aria-label"] || (typeof p.title === "string" ? p.title : "详情")
          }
          headerIconName={p.headerIconName}
          closeIconSize={p.closeIconSize}
          width={measure(p.drawer ? p.size : p.width)}
          hideDismissButton={p.showClose === false}
          footer={
            footer ? (
              <div className="ui-dialog__footer">{footer}</div>
            ) : undefined
          }
          onDismiss={({ detail }: any) => dismiss(detail.reason)}
        >
          {body}
        </Surface>
      )}
    </div>
  );
}
export const UiDrawer = (p: any) => <UiDialog {...p} drawer />;
