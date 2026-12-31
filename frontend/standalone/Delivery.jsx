import React, { useState } from "react";
import { UiButton, UiCard, UiSwitch, UiAlert, UiMessage } from "../src/ui";
import { api, dateLabel } from "./api";
import { Field, Pick, Popup, useTask } from "./Management";
import { AuthFields, useSecurityData } from "./Security";

export default function Delivery() {
  const { data, error, load } = useSecurityData("security", 5000);
  if (!data)
    return <UiAlert title={error || "正在读取发送设置…"} closable={false} />;
  return (
    <DeliveryForm
      data={data.delivery}
      error={error}
      load={load}
      mfa={data.enabled}
    />
  );
}
function DeliveryForm({ data, error, load, mfa }) {
  const [o, setOptions] = useState(data.options),
    [token, setToken] = useState(""),
    [smtp, setSMTP] = useState(""),
    [password, setPassword] = useState(""),
    [again, setAgain] = useState(""),
    [auth, setAuth] = useState({}),
    [action, setAction] = useState(""),
    [busy, run] = useTask();
  const set = (k, v) => setOptions((prev) => ({ ...prev, [k]: v }));
  const toggle = (key, label) => (
    <div className="delivery-switch">
      <UiSwitch
        aria-label={label}
        modelValue={o[key]}
        onUpdateModelValue={(v) => set(key, v)}
      />
      <strong>{label}</strong>
    </div>
  );
  const field = (key, label, placeholder) => (
    <Field
      key={key}
      id={"dest-" + key}
      label={label}
      value={o[key] || ""}
      change={(v) => set(key, v)}
      placeholder={placeholder}
    />
  );
  const telegram = o.alerts || o.telegram;
  const enabled = o.telegram || o.email;
  const dirty = !!(
    token ||
    smtp ||
    password ||
    again ||
    JSON.stringify(o) !== JSON.stringify(data.options)
  );
  const submit = () =>
    run(async () => {
      if (action === "save") {
        if (enabled && password !== again) throw Error("两次备份密码不一致");
        const result = await api("security/delivery", "POST", {
          ...auth,
          options: o,
          bot_token: token,
          smtp_password: smtp,
          backup_password: password,
        });
        setOptions(result.options);
        setToken("");
        setSMTP("");
        setPassword("");
        setAgain("");
        UiMessage.success("通知与备份设置已保存");
      } else {
        await api("security/send", "POST", auth);
        UiMessage.success("已提交加密备份，请查看下方发送记录");
      }
      setAction("");
      setAuth({});
      await load();
    });
  const test = (channel) =>
    run(async () => {
      await api("security/test", "POST", { channel });
      UiMessage.success("已提交测试消息");
      await load();
    });
  const placeholder = (saved) => (saved ? "已保存，留空保留原值" : "请输入");
  return (
    <>
      {error && <UiAlert title={error} type="warning" closable={false} />}
      <UiCard header="Telegram 机器人">
        <div className="delivery-switches">
          {toggle("alerts", "异常登录提醒")}
          {toggle("telegram", "Telegram 自动备份")}
        </div>
        {telegram && (
          <>
            <p className="ao-muted">
              在 Telegram 通过 @BotFather
              创建专用机器人。每位收件人先私聊机器人发送 /start。填写正整数私聊
              Chat ID，不能填写用户名或群组 ID。
            </p>
            <div className="ao-grid">
              <Field
                label="Bot Token"
                id="bot-token"
                secret
                value={token}
                change={setToken}
                placeholder={placeholder(data.has_bot)}
              />
              {o.alerts &&
                field("alert_id", "登录提醒接收人 Chat ID", "例如 123456789")}
              {o.telegram &&
                field(
                  "backup_id",
                  "备份接收人 Chat ID",
                  "可以与提醒接收人不同",
                )}
            </div>
          </>
        )}
      </UiCard>
      <UiCard header="邮件附件">
        {toggle("email", "邮件自动备份")}
        {o.email && (
          <>
            <p className="ao-muted">
              使用支持加密连接的公网 SMTP 服务。请在邮箱中开启 SMTP
              并申请授权码。备份过大时可能超出邮箱附件限制。
            </p>
            <div className="ao-grid">
              {field("host", "SMTP 服务器", "例如 smtp.example.com")}
              <Pick
                label="连接方式"
                value={String(o.port)}
                change={(v) => set("port", Number(v))}
                options={[
                  ["465", "465 · TLS"],
                  ["587", "587 · STARTTLS"],
                ]}
              />
              {field("username", "SMTP 用户名", "通常是完整邮箱地址")}
              <Field
                label="SMTP 授权码"
                id="smtp-password"
                secret
                value={smtp}
                change={setSMTP}
                placeholder={placeholder(data.has_smtp)}
              />
              {field("from", "发件邮箱", "backup@example.com")}
              {field("to", "收件邮箱", "admin@example.com")}
            </div>
          </>
        )}
      </UiCard>
      {enabled && (
        <UiCard header="每日加密备份">
          <div className="ao-grid">
            {field("at", "每天发送时间（北京时间）", "03:00")}
            <Field
              id="scheduled-pass"
              label="独立备份密码"
              secret
              value={password}
              change={setPassword}
              placeholder={placeholder(data.has_password)}
            />
            <Field
              id="scheduled-confirm"
              label="确认备份密码"
              secret
              value={again}
              change={setAgain}
              placeholder={placeholder(data.has_password)}
            />
          </div>
          <p className="ao-muted">
            请使用至少 12 个字符的独立密码。备份包含站点、DNS
            凭据和证书。只发送加密 .gwb
            文件，不附带密码。请将密码单独保存，换机后在“备份与恢复”中导入。
          </p>
        </UiCard>
      )}
      <div className="ao-actions delivery-actions">
        <UiButton
          type="primary"
          id="save-delivery"
          disabled={data.running || busy || !dirty}
          onClick={() => setAction("save")}
        >
          保存设置
        </UiButton>
        {enabled && (
          <UiButton
            id="send-backup"
            disabled={dirty || busy || data.running}
            onClick={() => setAction("send")}
          >
            立即发送备份
          </UiButton>
        )}
        {data.running ? (
          <span>正在发送…</span>
        ) : (
          dirty && <span>请先保存设置，再发送测试消息。</span>
        )}
      </div>
      <UiCard header="发送记录">
        {!telegram && !o.email && (
          <p className="ao-muted">
            当前未启用外部发送，安全提醒仍保存在管理员审计日志中。
          </p>
        )}
        {[
          ["alerts", "异常登录提醒", o.alerts],
          ["telegram", "Telegram 备份", o.telegram],
          ["email", "邮件备份", o.email],
        ].map(([channel, title, on]) => {
          if (!on) return null;
          const result = data.results?.[channel];
          return (
            <div className="security-row delivery-result" key={channel}>
              <strong>{title}</strong>
              <span
                className={result && !result.success ? "delivery-error" : ""}
              >
                {result
                  ? dateLabel(result.at) + " · " + result.message
                  : "暂无记录"}
              </span>
              <UiButton
                disabled={busy || data.running || dirty}
                onClick={() => test(channel)}
              >
                发送测试消息
              </UiButton>
            </div>
          );
        })}
      </UiCard>
      {action && (
        <Popup
          title={
            action === "save" ? "确认通知与备份设置" : "确认立即发送加密备份"
          }
          close={() => {
            setAction("");
            setAuth({});
          }}
          busy={busy}
          submit={submit}
          label={action === "save" ? "确认保存" : "确认发送"}
        >
          {action === "save" && o.alerts && (
            <p>登录提醒将发给 Telegram 用户 {o.alert_id}。</p>
          )}
          {enabled && (
            <p>
              加密备份将发送至{" "}
              {[o.telegram && "Telegram 用户 " + o.backup_id, o.email && o.to]
                .filter(Boolean)
                .join("、")}
              。请核对收件人，并确认已单独保存备份密码。
            </p>
          )}
          <AuthFields value={auth} change={setAuth} mfa={mfa} />
        </Popup>
      )}
    </>
  );
}
