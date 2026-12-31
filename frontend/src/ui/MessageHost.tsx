import { useLayoutEffect, useState } from "react";
import { createPortal } from "react-dom";
import { observer } from "mobx-react-lite";
import { Flashbar } from "../kube-design/catalog";
import { notifications } from "./messages";

export default observer(function MessageHost() {
  const [host, setHost] = useState<HTMLElement>(document.body);
  useLayoutEffect(() => {
    // Native modals make the rest of the document inert. Keep notifications
    // inside the active dialog so they remain visible and can be dismissed.
    function syncHost() {
      const dialogs =
        document.querySelectorAll<HTMLDialogElement>("dialog[open]");
      const next = dialogs[dialogs.length - 1] || document.body;
      setHost((previous) => (previous === next ? previous : next));
    }
    syncHost();
    const observer = new MutationObserver(syncHost);
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ["open"],
    });
    return () => observer.disconnect();
  }, []);
  return createPortal(
    <div className="kube-notifications">
      <Flashbar items={notifications.value} />
    </div>,
    host,
  );
});
