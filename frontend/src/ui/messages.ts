import { shallowCell as shallowRef } from "../observable-state";
export const notifications = shallowRef<any[]>([]);
let notificationId = 0;
function notify(
  value: string | { message: string; type?: string },
  type = "info",
) {
  const content = typeof value === "string" ? value : value.message;
  const kind = typeof value === "string" ? type : value.type || type;
  if (kind === "error") {
    const existing = notifications.value.find(
      (item) => item.type === kind && item.content === content,
    );
    if (existing) return existing.id;
  }
  const id = String(++notificationId);
  const dismiss = () =>
    (notifications.value = notifications.value.filter(
      (item) => item.id !== id,
    ));
  notifications.value = [
    ...notifications.value,
    {
      id,
      type: kind,
      content,
      dismissible: true,
      dismissLabel: "关闭消息",
      onDismiss: dismiss,
    },
  ].slice(-4);
  if (kind !== "error") setTimeout(dismiss, 6000);
  return id;
}
export const UiMessage = Object.assign(notify, {
  success: (value: string) => notify(value, "success"),
  error: (value: string) => notify(value, "error"),
  warning: (value: string) => notify(value, "warning"),
  info: (value: string) => notify(value, "info"),
  closeAll: () => (notifications.value = []),
});
export type Confirmation = {
  id: number;
  message: string;
  title: string;
  options: any;
  prompt: boolean;
  resolve: (value: any) => void;
  reject: (reason: string) => void;
};
export const confirmation = shallowRef<Confirmation | undefined>(undefined);
let id = 0;
function close(reason = "close") {
  confirmation.value?.reject(reason);
  confirmation.value = undefined;
}
function open(
  message: string,
  title: string,
  options: any = {},
  prompt = false,
) {
  close();
  return new Promise<any>((resolve, reject) => {
    confirmation.value = {
      id: ++id,
      message,
      title,
      options,
      prompt,
      resolve,
      reject,
    };
  });
}
export const UiMessageBox = {
  confirm: (message: string, title: string, options?: any) =>
    open(message, title, options),
  prompt: (message: string, title: string, options?: any) =>
    open(message, title, options, true),
  close,
};
