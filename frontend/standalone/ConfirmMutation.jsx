import React, { useEffect, useState, useRef } from "react";
import { UiAlert } from "../src/ui";
import { Popup } from "./Forms";
import { AuthFields } from "./Security";
import { registerConfirmation } from "./api";

export default function ConfirmMutation() {
  const active = useRef(null),
    [task, setTask] = useState(null),
    [auth, setAuth] = useState({}),
    [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  useEffect(() => {
    const unregister = registerConfirmation(
      (action, mfa, send) =>
        new Promise((resolve, reject) => {
          if (active.current) {
            reject(Error("请先完成当前验证"));
            return;
          }
          const job = { action, mfa, send, resolve, reject };
          active.current = job;
          setTask(job);
        }),
    );
    return () => {
      unregister();
      active.current?.reject("cancel");
      active.current = null;
    };
  }, []);
  if (!task) return null;
  function close() {
    active.current = null;
    setBusy(false);
    setTask(null);
    setAuth({});
    setError("");
  }
  async function submit() {
    if (busy || active.current !== task) return;
    if (!auth.current_password || (task.mfa && !auth.otp?.trim())) {
      setError("请填写当前管理员密码和所需验证码");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const result = await task.send(auth);
      close();
      task.resolve(result);
    } catch (e) {
      if (e.status === 403 && active.current === task) {
        setAuth({});
        setBusy(false);
        setError(e.message);
        return;
      }
      close();
      task.reject(e);
    }
  }
  return (
    <Popup
      title="敏感操作验证"
      icon="shield"
      busy={busy}
      close={() => {
        close();
        task.reject("cancel");
      }}
      submit={submit}
      label="验证并继续"
      submitID="confirm-operation"
    >
      <p className="access-url">{task.action}</p>
      {!window.isSecureContext && (
        <UiAlert
          type="warning"
          title="当前为 HTTP 连接，请仅在可信网络操作，建议使用 HTTPS 后台。"
          closable={false}
        />
      )}
      {error && <UiAlert type="error" title={error} closable={false} />}
      <AuthFields mfa={task.mfa} value={auth} change={setAuth} />
    </Popup>
  );
}
